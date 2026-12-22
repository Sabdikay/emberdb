package playground

import (
	"errors"
	"math/rand"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
)

// TestLive does what a busy visitor does, all at once: the bank works, a
// console reads and writes, the page keeps looking, and the power goes out
// again and again at any moment, also during recovery.
func TestLive(t *testing.T) {
	m := newMachine(t, 1)
	m.pace = func(crashfs.Op) time.Duration { return 100 * time.Microsecond }
	stop := make(chan struct{})
	var wg sync.WaitGroup
	loop := func(what func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
					what(i)
				}
				if runtime.GOARCH == "wasm" {
					time.Sleep(time.Microsecond) // otherwise nobody else gets a turn
				}
			}
		}()
	}
	run := func(script string) {
		out, err := m.Run(script)
		if err == nil && len(out) > 0 {
			err = out[len(out)-1].Err
		}
		var power powerError
		if err != nil && !errors.As(err, &power) {
			t.Errorf("%s: %v", script, err)
		}
		if err != nil {
			time.Sleep(100 * time.Microsecond)
		}
	}
	loop(func(int) { run("SELECT sum(balance) FROM accounts; SELECT count(*) FROM transfers") })
	loop(func(i int) {
		run("BEGIN; UPDATE accounts SET balance = balance + 1 WHERE id = 1; UPDATE accounts SET balance = balance - 1 WHERE id = 2; COMMIT")
	})
	loop(func(int) { m.State(); time.Sleep(50 * time.Microsecond) })

	rng := rand.New(rand.NewSource(1))
	cuts, late := 60, 0
	for i := 0; i < cuts; i++ {
		go m.Work(0)
		time.Sleep(time.Duration(rng.Intn(3000)) * time.Microsecond)
		m.Cut()
		for again := true; again; {
			again = rng.Intn(3) == 0
			if again {
				soon := time.Duration(rng.Intn(500)) * time.Microsecond
				go func() {
					time.Sleep(soon)
					m.Cut()
				}()
			}
			if err := m.Start(); errors.Is(err, errNoPower) {
				late++
				m.Cut() // wait for the other one
			} else if err != nil {
				t.Fatal(err)
			} else {
				again = false
			}
		}
		if s := m.State(); s.Broken {
			t.Fatalf("cut %d: %s", i, s.Verdict)
		} else if s.Power == On && !strings.Contains(s.Verdict, "add up to 10,000") {
			t.Fatalf("cut %d: %q", i, s.Verdict)
		}
	}
	close(stop)
	wg.Wait()
	m.Cut()
	if s := m.State(); s.Transfers <= 30 || s.Cuts < cuts {
		t.Errorf("%d transfers and %d cuts", s.Transfers, s.Cuts)
	}
	t.Logf("%d transfers, %d of your changes, %d cuts, %d of them during recovery", m.transfers, m.yours, m.cuts, late)
}

// TestTortureNoticesALoss runs the cuts on a database that never syncs.
func TestTortureNoticesALoss(t *testing.T) {
	m := newMachine(t, 1)
	m.noSync = true
	var sum Tally
	err := m.torture(100, rand.New(rand.NewSource(1)), &sum, nil)
	if err == nil || !strings.Contains(err.Error(), "bug") || sum.Cuts < 1 || sum.Cuts > 20 {
		t.Errorf("without syncs, %+v ends with error %v", sum, err)
	}
	// The last cut counts as well. Here it is the first one without syncs.
	found := 0
	for seed := int64(1); seed <= 20; seed++ {
		m := newMachine(t, seed)
		m.noSync = true
		if m.torture(2, rand.New(rand.NewSource(seed)), &sum, nil) != nil {
			found++
		}
	}
	if found < 5 {
		t.Errorf("without syncs, only %d of 20 cuts lost something", found)
	}
}

// TestTally compares the tally with the books of the bank, after every cut.
func TestTally(t *testing.T) {
	m := newMachine(t, 1)
	first := m.transfers
	var sum Tally
	err := m.torture(60, rand.New(rand.NewSource(1)), &sum, func(now Tally) {
		if now.Confirmed+now.Kept != m.transfers-first {
			t.Errorf("the tally is %+v after %d transfers", now, m.transfers-first)
		}
	})
	if err != nil || sum.Kept == 0 {
		t.Errorf("the tally is %+v, error %v", sum, err)
	}
}

func TestTorture(t *testing.T) {
	var last Tally
	calls := 0
	tally, err := Torture(300, 1, func(now Tally) {
		if calls++; now.Cuts != calls || now.Confirmed < last.Confirmed {
			t.Errorf("after %+v the tally is %+v", last, now)
		}
		last = now
	})
	if err != nil {
		t.Fatal(err)
	}
	if tally.Cuts != 300 || tally.Confirmed < 300 || tally.Kept < 30 || tally.Kept >= 270 || tally.Recoveries < 10 {
		t.Errorf("the tally is %+v", tally)
	}
	if calls != 300 {
		t.Errorf("progress was reported %d times", calls)
	}
	t.Logf("%+v", tally)
	again, err := Torture(300, 1, nil)
	if err != nil || again != tally {
		t.Errorf("the same seed gives %+v, %v", again, err)
	}
	if other, _ := Torture(300, 2, nil); other == tally {
		t.Error("another seed gives the same cuts")
	}
}
