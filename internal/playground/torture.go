package playground

import (
	"errors"
	"math/rand"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
)

// Tally is the result of many power cuts.
type Tally struct {
	Cuts       int // power cuts so far
	Recoveries int // how many of them hit the recovery from the one before
	Confirmed  int // transfers that were confirmed, and found after every cut
	Kept       int // transfers that were found although nobody had been told
}

// cutsPerBank is how many cuts one bank lives through. After that a new one
// opens, so that comparing its books after every cut stays quick.
const cutsPerBank = 25

// Torture cuts the power n times, each time in an operation picked at random,
// and compares the database with what was confirmed after every cut. The disk
// takes no time. progress, if it is not nil, is called after every cut. An
// error means that a database lost something, or did not open any more.
func Torture(n int, seed int64, progress func(Tally)) (Tally, error) {
	rng := rand.New(rand.NewSource(seed))
	var sum Tally
	for sum.Cuts < n {
		cuts := cutsPerBank
		if cuts > n-sum.Cuts {
			cuts = n - sum.Cuts
		}
		m, err := build(rng.Int63(), 10)
		if err != nil {
			return sum, err
		}
		m.blind = true
		if err := m.torture(cuts, rng, &sum, progress); err != nil {
			return sum, err
		}
	}
	return sum, nil
}

// torture runs the machine through some cuts and adds them to sum.
func (m *Machine) torture(cuts int, rng *rand.Rand, sum *Tally, progress func(Tally)) error {
	var err error
	before, first := *sum, m.transfers
	for i := 0; i < cuts; i++ {
		// Thirty operations are a recovery, some transfers and maybe a
		// checkpoint among them.
		left := 1 + rng.Intn(30)
		m.pace = func(crashfs.Op) time.Duration {
			if left--; left == 0 {
				m.powerOff()
			}
			return 0
		}
		if i > 0 {
			err = m.restarted()
		}
		if err == errNoPower {
			sum.Recoveries++
		}
		for err == nil {
			err = m.transfer()
		}
		if err != errNoPower {
			return err
		}
		err = nil
		m.Cut()
		sum.Cuts++
		sum.Kept = before.Kept + m.surprises
		sum.Confirmed = before.Confirmed + m.transfers - first - m.surprises
		if progress != nil {
			progress(*sum)
		}
	}
	m.pace = atOnce
	return m.restarted()
}

// restarted turns the power on. It is an error if the database then holds
// something else than it should.
func (m *Machine) restarted() error {
	err := m.Start()
	if m.broken {
		return errors.New(m.verdict)
	}
	return err
}
