package playground

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
)

// show writes outputs as "SQL: result" lines.
func show(out []Output) string {
	var lines []string
	for _, o := range out {
		switch {
		case o.Err != nil:
			lines = append(lines, o.SQL+": ! "+o.Err.Error())
		case o.Columns != nil:
			var rows []string
			for _, row := range o.Rows {
				rows = append(rows, strings.TrimSuffix(fmt.Sprintln(row...), "\n"))
			}
			lines = append(lines, o.SQL+": "+strings.Join(o.Columns, " ")+": "+strings.Join(rows, ", ")+": "+o.Note)
		default:
			lines = append(lines, o.SQL+": "+o.Note)
		}
	}
	return strings.Join(lines, "\n")
}

func TestConsole(t *testing.T) {
	const small = "CREATE TABLE t (n INTEGER PRIMARY KEY, s TEXT); INSERT INTO t (s) VALUES ('a'), ('b');"
	for _, c := range []struct{ script, want string }{
		{"", ""},
		{"-- nothing but a comment\n;", ""},
		{"SELECT 1 + 1 AS two", "SELECT 1 + 1 AS two: two: 2: 1 row"},
		{" select name -- who; is\n from accounts where id < 3 order by id ;; -- end", "select name -- who; is\n from accounts where id < 3 order by id: name: Ana, Bo: 2 rows"},
		{"SELECT ';' AS a, 'g\u00fc\u00e7' AS \"\u00fc;\"; SELECT 2", "SELECT ';' AS a, 'g\u00fc\u00e7' AS \"\u00fc;\": a \u00fc;: ; g\u00fc\u00e7: 1 row\nSELECT 2: 2: 2: 1 row"},
		{"UPDATE accounts SET balance = balance + 1 WHERE id = 1", "UPDATE accounts SET balance = balance + 1 WHERE id = 1: 1 row changed"},
		{small + "DELETE FROM t; SELECT * FROM t", "" +
			"CREATE TABLE t (n INTEGER PRIMARY KEY, s TEXT): Done\n" +
			"INSERT INTO t (s) VALUES ('a'), ('b'): 2 rows changed\n" +
			"DELETE FROM t: 2 rows changed\n" +
			"SELECT * FROM t: n s: : 0 rows"},
		{"SELECT nosuch FROM accounts; SELECT 1", "SELECT nosuch FROM accounts: ! no such column: nosuch"},
		{"BEGIN; DELETE FROM transfers; ROLLBACK; SELECT count(*) > 0 AS there FROM transfers", "" +
			"BEGIN: Done\nDELETE FROM transfers: 30 rows changed\nROLLBACK: Done\n" +
			"SELECT count(*) > 0 AS there FROM transfers: there: 1: 1 row"},
		{"BEGIN; DELETE FROM transfers WHERE id = 1", "" +
			"BEGIN: Done\nDELETE FROM transfers WHERE id = 1: 1 row changed\n" +
			"ROLLBACK: The script ended inside a transaction, so it was rolled back"},
		{"COMMIT", "COMMIT: ! no transaction is open"},
		{"SELECT ?", "SELECT ?: ! statement needs 1 parameter, got 0"},
	} {
		m := newMachine(t, 1)
		out, err := m.Run(c.script)
		if err != nil {
			t.Errorf("%s: %v", c.script, err)
			continue
		}
		if got := show(out); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.script, got, c.want)
		}
		// Whatever the script did, the ledger must have followed.
		m.Cut()
		restart(t, m, c.script)
	}

	m := newMachine(t, 1)
	if out, err := m.Run("DELETE FROM transfers;\nSELEC 1"); err == nil || out != nil || !strings.Contains(err.Error(), "line 2, column 1") {
		t.Errorf("a script with a typo gives %q, %v", show(out), err)
	}
	if got := ask(t, m, "SELECT count(*) FROM transfers"); got == "0" {
		t.Error("the part of the script before the typo ran")
	}
}

// TestCountsYourChanges checks which scripts count as changes of the visitor.
func TestCountsYourChanges(t *testing.T) {
	m := newMachine(t, 1)
	for _, c := range []struct {
		script string
		yours  int
	}{
		{"SELECT 1; EXPLAIN SELECT * FROM accounts", 0},
		{"BEGIN; SELECT 1; COMMIT", 0},
		{"BEGIN; DELETE FROM transfers WHERE id = 1; ROLLBACK", 0},
		{"DELETE FROM nosuch", 0},
		{"DELETE FROM transfers WHERE id = 1", 1},
		{"BEGIN; DELETE FROM transfers WHERE id = 2; DELETE FROM transfers WHERE id = 3; COMMIT", 1},
		{"DELETE FROM transfers WHERE id = 4; DELETE FROM transfers WHERE id = 5", 2},
	} {
		before := m.yours
		if _, err := m.Run(c.script); err != nil {
			t.Fatal(err)
		}
		if got := m.yours - before; got != c.yours {
			t.Errorf("%s counts as %d changes, want %d", c.script, got, c.yours)
		}
	}
}

// TestReadingDoesNotWait runs a query while a transfer is being written and
// takes for ever. The query must see the state before it.
func TestReadingDoesNotWait(t *testing.T) {
	m := newMachine(t, 1)
	before := ask(t, m, "SELECT count(*) FROM transfers")
	started := make(chan struct{}, 1)
	m.pace = func(crashfs.Op) time.Duration {
		started <- struct{}{}
		return time.Hour
	}
	done := make(chan error)
	go func() { done <- m.transfer() }()
	<-started
	if got := ask(t, m, "SELECT count(*) FROM transfers"); got != before {
		t.Errorf("a query during the transfer counts %s transfers, want %s", got, before)
	}
	m.Cut()
	if err := <-done; !errors.Is(err, errNoPower) {
		t.Errorf("the transfer ends with %v", err)
	}
}

// TestWritingWaitsItsTurn starts a script that writes while a transfer is
// being written. It must not clash with the transfer but run after it.
func TestWritingWaitsItsTurn(t *testing.T) {
	m := newMachine(t, 1)
	started, goOn := make(chan struct{}), make(chan struct{})
	m.pace = func(crashfs.Op) time.Duration {
		started <- struct{}{}
		<-goOn
		return 0
	}
	done := make(chan error)
	go func() { done <- m.transfer() }()
	<-started
	out := make(chan string)
	go func() {
		o, err := m.Run("BEGIN; UPDATE accounts SET balance = 5 WHERE id = 1; COMMIT; SELECT balance FROM accounts WHERE id = 1")
		out <- fmt.Sprint(show(o), err)
	}()
	time.Sleep(20 * time.Millisecond) // enough for the script to get as far as it can
	go func() {
		for range started {
		}
	}()
	close(goOn)
	if err := <-done; err != nil {
		t.Errorf("the transfer: %v", err)
	}
	if got := <-out; !strings.HasSuffix(got, ": balance: 5: 1 row<nil>") {
		t.Errorf("the script: %s", got)
	}
}

// TestBankClosesWithThePower checks that a bank does not go on when the power
// is back. The next one is opened by whoever turned it on.
func TestBankClosesWithThePower(t *testing.T) {
	m := newMachine(t, 1)
	closed := make(chan struct{})
	go func() { m.Work(time.Millisecond); close(closed) }()
	for m.State().Transfers < 33 {
		time.Sleep(time.Millisecond)
	}
	m.Cut()
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Error("the bank is still open")
	}
}

// TestBankStops takes the bank its tables away. It says what is wrong, and
// goes on once they are back.
func TestBankStops(t *testing.T) {
	m := newMachine(t, 1)
	ask(t, m, "UPDATE accounts SET balance = 0")
	go m.Work(time.Millisecond)
	wait := func(what string, done func(State) bool) {
		t.Helper()
		for i := 0; !done(m.State()); i++ {
			if i > 5000 {
				t.Fatalf("%s: %+v", what, m.State())
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait("no money", func(s State) bool { return strings.Contains(s.Stuck, "needs money") })
	ask(t, m, "UPDATE accounts SET balance = 1")
	n := m.State().Transfers
	wait("money again", func(s State) bool { return s.Stuck == "" && s.Transfers > n })
	ask(t, m, "DROP TABLE accounts")
	wait("no accounts", func(s State) bool { return strings.Contains(s.Stuck, "accounts") })
	m.Cut()
	restart(t, m, "without accounts")
	if s := m.State(); strings.Contains(s.Verdict, "add up") {
		t.Errorf("without accounts the verdict is %q", s.Verdict)
	}
}
