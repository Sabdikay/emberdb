package playground

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
)

// draw writes the blocks of a file as one character each: # is kept, + may
// still be lost, and a digit is a torn block with that many tenths of it there.
func draw(f File) string {
	var b strings.Builder
	for _, bl := range f.Blocks {
		switch {
		case bl.Part < 100:
			b.WriteByte(byte('0' + bl.Part/10))
		case bl.Kept:
			b.WriteByte('#')
		default:
			b.WriteByte('+')
		}
	}
	return b.String()
}

// TestPictureOfATransfer follows the two files through one transfer. While the
// record is written it is announced, once written it is at risk, and the sync
// keeps it.
func TestPictureOfATransfer(t *testing.T) {
	m := newMachine(t, 1)
	for len(m.State().Files[1].Blocks) > 6 { // stay clear of a checkpoint
		if err := m.transfer(); err != nil {
			t.Fatal(err)
		}
	}
	before := m.State()
	log := draw(before.Files[1])
	if strings.Trim(log, "#") != "" || strings.Trim(draw(before.Files[0]), "#") != "" {
		t.Fatalf("something is at risk between transfers: %q", log)
	}
	if before.Step != nil || before.Running != nil {
		t.Errorf("something is under way between transfers: %+v, %+v", before.Step, before.Running)
	}

	var steps []State
	m.pace = func(crashfs.Op) time.Duration { return 7 * time.Millisecond }
	m.watch = func() {
		if s := m.State(); s.Step != nil {
			steps = append(steps, s)
		}
	}
	if err := m.transfer(); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 {
		t.Fatalf("a transfer has %d steps, want a write and a sync", len(steps))
	}
	w, y := steps[0], steps[1]
	n := w.Step.Count
	if w.Step.Sync || w.Step.File != 1 || w.Step.First != len(log) || n < 2 || w.Step.Takes != 7*time.Millisecond {
		t.Errorf("the write is %+v after %d blocks", *w.Step, len(log))
	}
	if got := draw(w.Files[1]); got != log {
		t.Errorf("during the write the log is %q, want %q", got, log)
	}
	if !y.Step.Sync || y.Step.File != 1 || y.Step.ID == w.Step.ID {
		t.Errorf("the sync is %+v", *y.Step)
	}
	if got := draw(y.Files[1]); got != log+strings.Repeat("+", n) {
		t.Errorf("during the sync the log is %q", got)
	}
	id := before.Latest[len(before.Latest)-1].ID + 1
	for _, s := range steps {
		if s.Running == nil || s.Running.ID != id || s.Transfers != before.Transfers {
			t.Errorf("transfer %d is under way as %+v, with %d confirmed", id, s.Running, s.Transfers)
		}
	}
	if want := fmt.Sprintf("Writing transfer %d to the log", id); w.Doing != want {
		t.Errorf("during the write: %q, want %q", w.Doing, want)
	}
	if want := fmt.Sprintf("Waiting until transfer %d is safe", id); y.Doing != want {
		t.Errorf("during the sync: %q, want %q", y.Doing, want)
	}
	after := m.State()
	if got := draw(after.Files[1]); got != log+strings.Repeat("#", n) {
		t.Errorf("after the transfer the log is %q", got)
	}
	if after.Transfers != before.Transfers+1 || after.Latest[len(after.Latest)-1].ID != id || len(after.Latest) != shownTransfers {
		t.Errorf("after the transfer: %d confirmed, latest %+v", after.Transfers, after.Latest)
	}
	if want := fmt.Sprintf("Transfer %d is confirmed", id); after.Doing != want {
		t.Errorf("after the transfer: %q, want %q", after.Doing, want)
	}
}

// TestWhatTheCutHit cuts the power in each operation of many transfers and
// compares what the page says about it with the operation and with the disk.
func TestWhatTheCutHit(t *testing.T) {
	seen := map[string]int{}
	for n := 1; n <= 45; n++ {
		for seed := int64(1); seed <= 4; seed++ {
			m := newMachine(t, 1)
			m.seed(seed)
			cutAt(m, n)
			for m.transfer() == nil {
			}
			op, _ := m.disk.underWay()
			old := m.disk
			m.Cut()
			s := m.State()
			change := m.running.String()
			db, log := draw(s.Files[0]), draw(s.Files[1])
			when := fmt.Sprintf("cut in operation %d (%+v), seed %d: %q, files %s %s", n, op, seed, s.Cut, db, log)
			_, kept := old.contents(op.Name)
			now, _ := m.disk.contents(op.Name)
			landed := len(now) - len(kept)

			switch m.hit.phase {
			case logging:
				said := change + " was being written to the log."
				if op.Kind == crashfs.OpSync {
					said = "before the disk could report that " + change + " is safe."
				}
				if !strings.Contains(s.Cut, said) {
					t.Errorf("%s: want %q", when, said)
				}
				switch {
				case landed == 0:
					said = "None of its"
				case strings.Trim(log, "#") == "" && op.Kind == crashfs.OpSync && landed == m.hit.size:
					said = "All of its"
				default:
					said = "Only " + comma(int64(landed)) + " of its"
				}
				if !strings.Contains(s.Cut, said) {
					t.Errorf("%s: want %q", when, said)
				}
				if op.Kind == crashfs.OpWrite && (m.hit.size != op.Len || landed >= op.Len) {
					t.Errorf("%s: %d of %d bytes are there", when, landed, m.hit.size)
				}
				seen[strings.Fields(said)[0]]++
			case copying:
				torn := strings.Trim(db, "#") != ""
				if !strings.Contains(s.Cut, "copied into the database file") || strings.Contains(s.Cut, "incomplete") != torn {
					t.Errorf("%s: torn is %v", when, torn)
				}
				seen["copying"]++
			case emptying:
				if !strings.Contains(s.Cut, "starting over") {
					t.Error(when)
				}
				seen["emptying"]++
			default:
				t.Errorf("%s: nothing seems to be under way", when)
			}

			m.pace = atOnce
			if err := m.Start(); err != nil {
				t.Fatal(err)
			}
			s = m.State()
			if strings.Contains(s.Verdict, "whole copy") != (strings.Trim(db, "#") != "") {
				t.Errorf("%s: the verdict is %q", when, s.Verdict)
			}
			if d := draw(s.Files[0]); strings.Trim(d, "#") != "" {
				t.Errorf("%s: after recovery the database file is %s", when, d)
			}
		}
	}
	for _, what := range []string{"None", "Only", "All", "copying", "emptying"} {
		if seen[what] == 0 {
			t.Errorf("no cut was of the kind %q: %v", what, seen)
		}
	}
}

func TestVerdictWords(t *testing.T) {
	transfer := &change{transfer: &Transfer{ID: 43}}
	yours := &change{}
	const books = " are there, and the accounts still add up to 10,000."
	const again = " Now try to hit a transfer while it is being written."
	for _, c := range []struct {
		v    verdict
		want string
	}{
		{verdict{transfers: 42, total: "10,000"}, "All 42 confirmed transfers" + books + again},
		{verdict{transfers: 42, total: "10,000", hit: hit{starting: true}}, "All 42 confirmed transfers" + books},
		{verdict{transfers: 42, total: "10,000", running: transfer, hit: hit{phase: logging, landed: 5}},
			"All 42 confirmed transfers" + books + " Transfer 43 is not: its record in the log was incomplete, so recovery left it out. Nobody had been told that it was done."},
		{verdict{transfers: 42, total: "10,000", running: transfer, hit: hit{phase: logging}},
			"All 42 confirmed transfers" + books + " Transfer 43 is not: nothing of it had reached the disk. Nobody had been told that it was done."},
		{verdict{transfers: 42, total: "10,000", running: transfer, kept: true, hit: hit{phase: copying, torn: []int{1}}},
			"All 42 confirmed transfers" + books + " Page 1 of the database file was incomplete, but the log had a whole copy of it. Transfer 43 is there too: all of it had reached the log, even though nobody had been told yet."},
		{verdict{transfers: 42, total: "10,000", running: transfer, kept: true, hit: hit{phase: copying, torn: []int{1, 2, 5}}},
			"All 42 confirmed transfers" + books + " Pages 1, 2 and 5 of the database file were incomplete, but the log had a whole copy of them. Transfer 43 is there too: all of it had reached the log, even though nobody had been told yet."},
		{verdict{transfers: 42, yours: 1, total: "0"}, "Everything that was confirmed is there, your changes included, and the accounts still add up to 0." + again},
		{verdict{transfers: 42, yours: 1}, "Everything that was confirmed is there, your changes included." + again},
		{verdict{transfers: 42, total: "10,000", running: yours, kept: true, hit: hit{phase: emptying}},
			"All 42 confirmed transfers" + books + " Your change is there too: all of it had reached the log, even though nobody had been told yet."},
	} {
		if got := c.v.String(); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.v, got, c.want)
		}
	}
}

func TestComma(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 7: "7", 999: "999", 1000: "1,000", -1234567: "-1,234,567", 100000: "100,000"} {
		if got := comma(n); got != want {
			t.Errorf("comma(%d) = %q, want %q", n, got, want)
		}
	}
}
