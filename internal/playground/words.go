package playground

import (
	"strconv"
	"strings"

	"github.com/retgere5/emberdb/internal/crashfs"
)

const reportBug = "That is a bug in emberdb. Please report it at https://github.com/retgere5/emberdb/issues."

// hit describes the moment the power went out.
type hit struct {
	starting bool    // the database was recovering from the cut before
	change   *change // the change under way
	phase    phase
	sync     bool // the disk was busy making sure of what it had been given

	size, landed int   // the bytes of the change's record in the log, and how many are there
	torn         []int // pages of the database file that are half written
}

// String tells what the power cut hit.
func (h hit) String() string {
	switch {
	case h.starting:
		return "The power went out again, this time while the database was recovering."
	case h.phase == idle || h.change == nil:
		return "The power went out between two transfers. Nothing was being written."
	case h.phase == copying:
		s := "The power went out while the log was being copied into the database file."
		if what, many := pages(h.torn); many {
			s += " " + what + " are incomplete."
		} else if what != "" {
			s += " " + what + " is incomplete."
		}
		return s
	case h.phase == emptying:
		return "The power went out while the log was starting over. All it held was already in the database file."
	}
	s := "The power went out while " + h.change.String() + " was being written to the log. "
	if h.sync {
		s = "The power went out before the disk could report that " + h.change.String() + " is safe. "
	}
	size := comma(int64(h.size))
	switch {
	case h.landed <= 0:
		return s + "None of its " + size + " bytes are there."
	case h.landed >= h.size:
		return s + "All of its " + size + " bytes are there, by luck."
	default:
		return s + "Only " + comma(int64(h.landed)) + " of its " + size + " bytes are there."
	}
}

// pages names pages of the database file, and tells whether there are several.
func pages(ids []int) (what string, many bool) {
	var s []string
	for _, id := range ids {
		s = append(s, strconv.Itoa(id))
	}
	switch n := len(s); n {
	case 0:
		return "", false
	case 1:
		return "Page " + s[0], false
	default:
		return "Pages " + strings.Join(s[:n-1], ", ") + " and " + s[n-1], true
	}
}

// verdict is what became of the database after a power cut in which nothing
// was lost.
type verdict struct {
	transfers, yours int    // confirmed before the cut
	total            string // of all accounts, if there are any
	hit              hit
	running          *change // the change under way
	kept             bool    // it is there
}

func (v verdict) String() string {
	s := "All " + strconv.Itoa(v.transfers) + " confirmed transfers are there"
	if v.yours > 0 {
		s = "Everything that was confirmed is there, your changes included"
	}
	if v.total != "" {
		s += ", and the accounts still add up to " + v.total
	}
	s += "."
	if what, many := pages(v.hit.torn); many {
		s += " " + what + " of the database file were incomplete, but the log had a whole copy of them."
	} else if what != "" {
		s += " " + what + " of the database file was incomplete, but the log had a whole copy of it."
	}
	if v.running == nil {
		if v.hit.change == nil && !v.hit.starting {
			s += " Now try to hit a transfer while it is being written."
		}
		return s
	}
	what := v.running.String()
	s += " " + strings.ToUpper(what[:1]) + what[1:]
	switch {
	case v.kept:
		return s + " is there too: all of it had reached the log, even though nobody had been told yet."
	case v.hit.phase == logging && v.hit.landed <= 0:
		s += " is not: nothing of it had reached the disk."
	default:
		s += " is not: its record in the log was incomplete, so recovery left it out."
	}
	return s + " Nobody had been told that it was done."
}

// doing says in a few words what the machine is busy with.
func (m *Machine) doing() string {
	_, busy := m.disk.underWay()
	switch {
	case m.power == Off || m.power == failing:
		return ""
	case busy && m.phase == copying:
		return "Copying the log into the database file"
	case m.power == Starting:
		return "Reading the log"
	case busy && m.phase == emptying:
		return "Starting the log over"
	case busy && m.running != nil && m.op.Kind == crashfs.OpSync:
		return "Waiting until " + m.running.String() + " is safe"
	case busy && m.running != nil:
		return "Writing " + m.running.String() + " to the log"
	case len(m.latest) > 0:
		return "Transfer " + strconv.FormatInt(m.latest[len(m.latest)-1].ID, 10) + " is confirmed"
	}
	return ""
}

// comma writes n with commas between the thousands.
func comma(n int64) string {
	s := strconv.FormatInt(n, 10)
	sign := ""
	if n < 0 {
		sign, s = "-", s[1:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}
