package emberdb

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/retgere5/emberdb/pkg/sql"
)

// attacks are names that change the statement they are pasted into, or that
// break it.
var attacks = []string{
	"ada' OR 'x' = 'x",
	"ada' --",
	"' OR 1 = 1 --",
	"'; DROP TABLE users; --",
	"x' OR name LIKE 'g%' OR 'a' = 'b",
	"O'Brien",
	"' /* ",
	"\\' OR 1 = 1 --",
	"''",
	"?",
}

// TestInjection pastes attacks into a statement, which changes how it parses,
// and passes the same strings as parameters, which must not change anything:
// they are names like any other, that can be stored and found.
func TestInjection(t *testing.T) {
	d, _ := openSQL(t)
	mustExec(t, d, "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, pin INTEGER NOT NULL)")
	mustExec(t, d, "INSERT INTO users (name, pin) VALUES ('ada', 4071), ('grace', 9265)")

	// harmless is the statement around any name that stays in its place.
	harmless := func(name string) string {
		return "SELECT id FROM users WHERE ((name = " + (&sql.StrLit{Value: name}).String() + ") AND (pin = 0))"
	}
	for _, a := range attacks {
		pasted := "SELECT id FROM users WHERE name = '" + a + "' AND pin = 0"
		if st, err := sql.Parse(pasted); err == nil && st.String() == harmless(a) && a != "?" {
			t.Errorf("%s is no attack: it parses as %s", a, st)
		}
		const q = "SELECT id FROM users WHERE name = ? AND pin = 0"
		if got := query(t, d, q, a); got != "" {
			t.Errorf("%s as a parameter lets in %s", a, got)
		}
		mustExec(t, d, "INSERT INTO users (name, pin) VALUES (?, 0)", a)
		if got := query(t, d, "SELECT name FROM users WHERE name = ? AND pin = 0", a); got != a {
			t.Errorf("%s stored as a name comes back as %s", a, got)
		}
		mustExec(t, d, "DELETE FROM users WHERE name = ?", a)
	}
	if got := query(t, d, "SELECT name FROM users"); got != "ada, grace" {
		t.Fatalf("users after all attacks: %s", got)
	}
}

// What a parameter cannot do: it is a value, never a name, and in a pattern
// the wildcards in it still count.
func TestParameterLimits(t *testing.T) {
	d, _ := openSQL(t)
	mustExec(t, d, "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT, pin INTEGER)")
	mustExec(t, d, "INSERT INTO users VALUES (1, 'grace', 9265), (2, 'ada', 4071)")
	if got := query(t, d, "SELECT name FROM users ORDER BY ?", "name"); got != "grace, ada" {
		t.Errorf("ORDER BY a parameter sorts by the constant 'name', so not at all; got %s", got)
	}
	if got := query(t, d, "SELECT name FROM users WHERE name LIKE ?", "%"); got != "grace, ada" {
		t.Errorf("a pattern of %% matches every name; got %s", got)
	}
	if got := execErr(d, "SELECT name FROM ?", "users"); got != "line 1, column 18: expected a table name, found ?" {
		t.Errorf("a parameter as a table name: %s", got)
	}
	// No value turns into another type to make a comparison work.
	if got := execErr(d, "SELECT id FROM users WHERE pin = ?", "0"); got != "cannot compare INTEGER with TEXT" {
		t.Errorf("a number compared with text: %s", got)
	}
}

// FuzzTextIsData puts any text through a statement both ways it can safely
// go: as a parameter, and as a literal written by StrLit. It must come back
// as it was.
func FuzzTextIsData(f *testing.F) {
	for _, a := range attacks {
		f.Add(a)
	}
	f.Add("\x00\xff\r\n\t")
	d, err := Open(f.TempDir() + "/fuzz.db")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { d.Close() })
	f.Fuzz(func(t *testing.T, s string) {
		r, err := d.Exec("SELECT ?, "+(&sql.StrLit{Value: s}).String(), s)
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if row := r.Rows[0]; len(row) != 2 || row[0] != s || row[1] != s {
			t.Fatalf("%q came back as %q", s, row)
		}
	})
}

// TestWithdrawTwice sends two requests for the same money. Checking the
// balance in one statement and taking the money in another lets both through.
// In a transaction the second one fails, and after its retry it sees that
// the money is gone.
func TestWithdrawTwice(t *testing.T) {
	d, _ := openSQL(t)
	mustExec(t, d, "CREATE TABLE accounts (id INTEGER PRIMARY KEY, balance INTEGER NOT NULL)")
	mustExec(t, d, "INSERT INTO accounts VALUES (1, 100)")
	const check, take = "SELECT id FROM accounts WHERE id = 1 AND balance >= 100", "UPDATE accounts SET balance = balance - 100 WHERE id = 1"

	first, second := query(t, d, check), query(t, d, check)
	for _, ok := range []string{first, second} {
		if ok == "1" {
			mustExec(t, d, take)
		}
	}
	if got := query(t, d, "SELECT balance FROM accounts"); got != "-100" {
		t.Fatalf("without a transaction both requests get the money; balance = %s", got)
	}

	mustExec(t, d, "UPDATE accounts SET balance = 100")
	c1, c2 := d.Conn(), d.Conn()
	defer c1.Close()
	defer c2.Close()
	for _, c := range []*Conn{c1, c2} {
		mustExec(t, c, "BEGIN")
		if got := query(t, c, check); got != "1" {
			t.Fatalf("the check in a transaction = %q", got)
		}
	}
	mustExec(t, c1, take)
	mustExec(t, c1, "COMMIT")
	if _, err := c2.Exec(take); !errors.Is(err, ErrConflict) {
		t.Fatalf("the second withdrawal = %v, want ErrConflict", err)
	}
	mustExec(t, c2, "ROLLBACK")
	mustExec(t, c2, "BEGIN")
	if got := query(t, c2, check); got != "" {
		t.Fatalf("the check after the retry = %q, want no row", got)
	}
	mustExec(t, c2, "ROLLBACK")

	// One statement that checks and takes at once is safe without either.
	mustExec(t, d, "UPDATE accounts SET balance = 100")
	const both = "UPDATE accounts SET balance = balance - 100 WHERE id = 1 AND balance >= 100"
	if a, b := mustExec(t, d, both).RowsAffected, mustExec(t, d, both).RowsAffected; a != 1 || b != 0 {
		t.Fatalf("two guarded withdrawals changed %d and %d rows, want 1 and 0", a, b)
	}
}

// A deleted row leaves the file: its page is written again without it, and a
// page that is no longer needed is written over with zeros.
func TestDeletedRowsLeaveTheFile(t *testing.T) {
	d, path := openSQL(t)
	mustExec(t, d, "CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)")
	c := d.Conn()
	mustExec(t, c, "BEGIN")
	for i := 0; i < 400; i++ {
		mustExec(t, c, "INSERT INTO notes VALUES (?, ?)", i, fmt.Sprintf("secret-%04d-%s", i, strings.Repeat("x", 50)))
	}
	mustExec(t, c, "COMMIT")
	found := func(i int) bool {
		t.Helper()
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		var all []byte
		for _, name := range []string{path, path + ".wal"} {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, b...)
		}
		var err error
		if d, err = Open(path); err != nil {
			t.Fatal(err)
		}
		return bytes.Contains(all, []byte(fmt.Sprintf("secret-%04d", i)))
	}
	if !found(200) {
		t.Fatal("the row is not in the file before it is deleted, so this test shows nothing")
	}
	mustExec(t, d, "DELETE FROM notes WHERE id BETWEEN 100 AND 300")
	for _, i := range []int{100, 200, 300} {
		if found(i) {
			t.Errorf("deleted row %d is still in the file", i)
		}
	}
	if !found(50) {
		t.Error("a row that was not deleted is gone from the file")
	}
	d.Close()
}
