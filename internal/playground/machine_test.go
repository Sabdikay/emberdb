package playground

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
	"github.com/retgere5/emberdb/pkg/db"
)

func newMachine(t *testing.T, seed int64) *Machine {
	t.Helper()
	m, err := build(seed, 30)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// cutAt makes the power go out in the n-th operation from now on. It returns
// a function that says how many operations there have been.
func cutAt(m *Machine, n int) (seen func() int) {
	i := 0
	m.pace = func(crashfs.Op) time.Duration {
		if i++; i == n {
			m.powerOff()
		}
		return 0
	}
	return func() int { return i }
}

// restart turns the power back on and fails the test unless the database
// holds what it should. The structure of the file is checked as well.
func restart(t *testing.T, m *Machine, when string) {
	t.Helper()
	m.pace = atOnce
	if err := m.Start(); err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	if s := m.State(); s.Power != On || s.Broken || s.Verdict == "" {
		t.Fatalf("%s: power %v, broken %v, verdict %q", when, s.Power, s.Broken, s.Verdict)
	}
	d, err := db.Open(fileName, &db.Options{FS: m.disk.left(1)})
	if err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	if err := d.Check(); err != nil {
		t.Fatalf("%s: %v", when, err)
	}
}

func ask(t *testing.T, m *Machine, q string) string {
	t.Helper()
	out, err := m.Run(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	last := out[len(out)-1]
	if last.Err != nil {
		t.Fatalf("%s: %v", q, last.Err)
	}
	var rows []string
	for _, row := range last.Rows {
		rows = append(rows, fmt.Sprint(row...))
	}
	return strings.Join(rows, ", ")
}

// TestCutAnywhere cuts the power in every operation of a dozen transfers,
// which includes checkpoints, and again in every operation of the recovery
// that follows some of the cuts.
func TestCutAnywhere(t *testing.T) {
	const transfers = 12
	m := newMachine(t, 1)
	count := cutAt(m, -1)
	for i := 0; i < transfers; i++ {
		if err := m.transfer(); err != nil {
			t.Fatal(err)
		}
	}
	ops := count()
	if ops < 2*transfers {
		t.Fatalf("%d transfers took only %d operations", transfers, ops)
	}

	phases := map[phase]int{}
	kept, dropped := 0, 0
	for n := 1; n <= ops; n++ {
		for seed := int64(1); seed <= 5; seed++ {
			when := fmt.Sprintf("cut in operation %d, seed %d", n, seed)
			m := newMachine(t, 1)
			m.seed(seed)
			cutAt(m, n)
			var err error
			for err == nil {
				err = m.transfer()
			}
			if !errors.Is(err, errNoPower) {
				t.Fatalf("%s: the transfer fails with %v", when, err)
			}
			m.Cut()
			phases[m.hit.phase]++
			before, running := m.confirmed, m.next

			if seed == 1 {
				for again := 1; ; again++ {
					seen := cutAt(m, again)
					if err := m.Start(); err == nil {
						if again < 3 {
							t.Fatalf("%s: a recovery takes %d operations", when, seen())
						}
						break
					} else if !errors.Is(err, errNoPower) {
						t.Fatalf("%s, again in operation %d of the recovery: %v", when, again, err)
					}
					m.Cut()
				}
				m.Cut()
			}
			restart(t, m, when)
			switch m.confirmed {
			case before:
				dropped++
			case running:
				kept++
			default:
				t.Fatalf("%s: the ledger changed on its own", when)
			}
			if got := ask(t, m, "SELECT sum(balance) FROM accounts"); got != "10000" {
				t.Fatalf("%s: the accounts add up to %s", when, got)
			}
			if err := m.transfer(); err != nil {
				t.Fatalf("%s: the next transfer: %v", when, err)
			}
		}
	}
	if kept < 20 || dropped < 20 {
		t.Errorf("the transfer under way was kept %d times and dropped %d times", kept, dropped)
	}
	for _, p := range []phase{logging, copying, emptying} {
		if phases[p] == 0 {
			t.Errorf("no cut hit phase %d", p)
		}
	}
}

// TestVerdictIsNotEmpty runs the same cuts on a database that never syncs.
// It loses confirmed transfers, and the verdict has to say so.
func TestVerdictIsNotEmpty(t *testing.T) {
	broken := 0
	for seed := int64(1); seed <= 40; seed++ {
		m := newMachine(t, seed)
		m.noSync = true
		m.Cut()
		m.Start()
		for i := 0; i < 3; i++ {
			if err := m.transfer(); err != nil {
				t.Fatal(err)
			}
		}
		m.Cut()
		m.Start()
		if s := m.State(); s.Broken {
			broken++
			if !strings.Contains(s.Verdict, "bug") {
				t.Errorf("a loss is reported as %q", s.Verdict)
			}
		}
	}
	if broken < 20 {
		t.Errorf("40 cuts without a single sync, and only %d are noticed", broken)
	}
}

// TestDumpShowsEveryDifference checks that whatever a statement changes can
// be seen in the dump the ledger is made of.
func TestDumpShowsEveryDifference(t *testing.T) {
	m := newMachine(t, 1)
	seen := map[string]string{m.confirmed: "the start"}
	for _, st := range []string{
		"CREATE TABLE t (a TEXT, b TEXT)",
		"CREATE TABLE u (a INTEGER, b TEXT)",
		"CREATE INDEX i ON t (a)",
		"CREATE UNIQUE INDEX j ON t (a)",
		"INSERT INTO t VALUES (NULL, 'x')",
		"UPDATE t SET a = 'NULL'",
		"UPDATE t SET a = ''",
		"UPDATE t SET a = '1'",
		"UPDATE t SET a = '1 \"x\"', b = ''",
		"UPDATE t SET a = '1', b = '\n'",
		"INSERT INTO u VALUES (1, 'x')",
		"INSERT INTO u VALUES (1, 'x')",
		"DROP INDEX i",
	} {
		ask(t, m, st)
		if before, ok := seen[m.confirmed]; ok {
			t.Errorf("after %s the dump is the same as after %s", st, before)
		}
		seen[m.confirmed] = st
	}
}

// TestCutBetweenTransfers cuts the power while nothing is going on.
func TestCutBetweenTransfers(t *testing.T) {
	m := newMachine(t, 1)
	if err := m.transfer(); err != nil {
		t.Fatal(err)
	}
	before := m.confirmed
	m.Cut()
	if s := m.State(); s.Power != Off || !strings.Contains(s.Cut, "between two transfers") {
		t.Errorf("after the cut: power %v, %q", s.Power, s.Cut)
	}
	m.Cut() // again: nothing to cut
	if err := m.transfer(); !errors.Is(err, errOff) {
		t.Errorf("a transfer without power gives %v", err)
	}
	if _, err := m.Run("SELECT 1"); !errors.Is(err, errOff) {
		t.Errorf("a query without power gives %v", err)
	}
	restart(t, m, "between transfers")
	if m.confirmed != before {
		t.Error("the state changed although nothing was under way")
	}
	if err := m.Start(); err == nil {
		t.Error("a machine that is on can be turned on")
	}
}

// TestCutDuringYourChange cuts the power in every operation of statements
// from the console, each of which changes many rows.
func TestCutDuringYourChange(t *testing.T) {
	for _, script := range []string{
		"UPDATE accounts SET balance = 0",
		"DROP TABLE transfers",
		"BEGIN; CREATE TABLE notes (n INTEGER, s TEXT); INSERT INTO notes VALUES (1, 'a'), (2, 'b'); COMMIT",
	} {
		kept, dropped := 0, 0
		for n := 1; ; n++ {
			m := newMachine(t, int64(n))
			m.seed(int64(n))
			seen := cutAt(m, n)
			before := m.confirmed
			out, err := m.Run(script)
			if err != nil {
				t.Fatal(err)
			}
			if seen() < n {
				if n < 3 {
					t.Fatalf("%s took %d operations", script, seen())
				}
				break
			}
			if last := out[len(out)-1]; !errors.Is(last.Err, errNoPower) {
				t.Fatalf("%s, cut in operation %d: %v", script, n, last.Err)
			}
			m.Cut()
			if s := m.State(); m.hit.phase == logging && !strings.Contains(s.Cut, "your change") {
				t.Errorf("%s, cut in operation %d: %q", script, n, s.Cut)
			}
			restart(t, m, fmt.Sprintf("%s, cut in operation %d", script, n))
			if m.confirmed == before {
				dropped++
			} else {
				kept++
			}
		}
		if kept+dropped < 2 {
			t.Errorf("%s: kept %d times, dropped %d times", script, kept, dropped)
		}
	}
}

// TestAnotherDatabase puts the disk of another machine in after a cut. Its
// database opens, but it holds something else.
func TestAnotherDatabase(t *testing.T) {
	m, other := newMachine(t, 1), newMachine(t, 2)
	m.Cut()
	other.Cut()
	m.disk = newDisk(other.disk.left(1), m.step, m.changed)
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	if s := m.State(); s.Power != On || !s.Broken || !strings.Contains(s.Verdict, "does not hold what was confirmed") {
		t.Errorf("power %v, broken %v, verdict %q", s.Power, s.Broken, s.Verdict)
	}
	m.Cut()
	restart(t, m, "after a loss that was reported")
}

// A database that does not open any more must not take the page down with it.
func TestDatabaseThatDoesNotOpen(t *testing.T) {
	m, err := build(1, 3)
	if err != nil {
		t.Fatal(err)
	}
	m.Cut()
	for _, name := range []string{fileName, fileName + ".wal"} {
		f, _, err := m.disk.OpenFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(make([]byte, pageSize), 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Start(); err == nil {
		t.Fatal("the database opened without its first page and without a log")
	}
	if s := m.State(); s.Power != On || !s.Broken || !strings.Contains(s.Verdict, "does not open any more") {
		t.Errorf("power %v, broken %v, verdict %q", s.Power, s.Broken, s.Verdict)
	}
	if _, err := m.Run("SELECT 1"); err != errNotOpen {
		t.Errorf("Run: %v, want %v", err, errNotOpen)
	}
	if err := m.transfer(); err != errNotOpen {
		t.Errorf("transfer: %v, want %v", err, errNotOpen)
	}
	m.Cut()
}

// TestNew looks at a machine the way the page does: it asks for the state
// whenever watch is called.
func TestNew(t *testing.T) {
	var m *Machine
	var seen []State
	m, err := New(1, func() { seen = append(seen, m.State()) })
	if err != nil {
		t.Fatal(err)
	}
	if s := m.State(); s.Power != On || s.Transfers != firstTransfers || len(s.Latest) != shownTransfers || s.Verdict != "" {
		t.Errorf("a new machine shows %+v", s)
	}
	began := time.Now()
	if err := m.transfer(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < 500*time.Millisecond {
		t.Errorf("a transfer in slow motion took %v", took)
	}
	written := false
	for _, s := range seen {
		written = written || s.Step != nil && s.Step.Count > 0 && s.Running != nil
	}
	if !written {
		t.Error("nobody saw the transfer being written")
	}
	if s := seen[len(seen)-1]; s.Transfers != firstTransfers+1 || s.Running != nil {
		t.Errorf("nobody saw that the transfer was confirmed, only %+v", s)
	}
	m.Cut()
	if s := seen[len(seen)-1]; s.Power != Off || s.Cut == "" {
		t.Errorf("nobody saw that the power went out, only %+v", s)
	}
}
