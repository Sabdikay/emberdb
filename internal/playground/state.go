package playground

import (
	"bytes"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
	"github.com/retgere5/emberdb/pkg/wal"
)

const shownTransfers = 5

// State is all there is to see at one moment.
type State struct {
	Power     Power
	Cuts      int        // how often the power went out
	Transfers int        // confirmed so far
	Latest    []Transfer // the last few of them, oldest first
	Running   *Transfer  // the one under way, if there is one
	Doing     string     // what the machine is doing, in a few words
	Stuck     string     // why the bank cannot go on, if it cannot
	Files     []File     // the database file and the log
	Step      *Step      // the operation under way, if there is one

	Cut     string // what the power cut hit, while the power is off
	Verdict string // what the database held after the last cut
	Broken  bool   // the database held something else than it should
}

// File is one of the two files, in the blocks the page draws it with: pages
// for the database file, and records, which hold a page each, for the log.
type File struct {
	Name   string
	Blocks []Block
}

// Block is a piece of a file.
type Block struct {
	Kept bool // it survives a power cut
	Part int  // how much of it is there, in percent: less than 100 if it is torn
}

// Step is an operation that is under way.
type Step struct {
	ID    int // counts up, so that two steps in a row can be told apart
	File  int // the index of the file
	Sync  bool
	First int // the blocks it writes
	Count int
	Takes time.Duration
}

// place is a block of a file, and scar what a power cut left in it.
type place struct{ file, block int }

type scar struct {
	part int
	data string
}

// layout says where the blocks of a file begin and how big they are.
var layouts = [2]struct {
	name        string
	first, size int
}{
	{fileName, 0, pageSize},
	{fileName + ".wal", wal.HeaderSize, wal.FrameHeaderSize + pageSize},
}

// State returns what there is to see now.
func (m *Machine) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := State{
		Power: m.power, Cuts: m.cuts, Transfers: m.transfers,
		Latest: append([]Transfer(nil), m.latest...),
		Doing:  m.doing(), Verdict: m.verdict, Broken: m.broken,
	}
	if m.power == failing {
		s.Power = Off
	}
	if m.power == Off {
		s.Cut = m.hit.String()
	}
	if m.stuck != nil {
		s.Stuck = m.stuck.Error()
	}
	if m.power == On && m.running != nil && m.running.transfer != nil {
		t := *m.running.transfer
		s.Running = &t
	}
	for i, l := range layouts {
		now, kept := m.disk.contents(l.name)
		f := File{Name: l.name}
		for b, lo := 0, l.first; lo < len(now); b, lo = b+1, lo+l.size {
			hi := lo + l.size
			if hi > len(now) {
				hi = len(now)
			}
			block := Block{Kept: hi <= len(kept) && bytes.Equal(now[lo:hi], kept[lo:hi]), Part: 100}
			if sc, ok := m.scars[place{i, b}]; ok && sc.data == string(now[lo:hi]) {
				block.Part = sc.part
			}
			f.Blocks = append(f.Blocks, block)
		}
		s.Files = append(s.Files, f)
	}
	if op, ok := m.disk.underWay(); ok && m.power != Off && m.power != failing {
		s.Step = m.describe(op)
	}
	return s
}

// describe says which blocks an operation touches.
func (m *Machine) describe(op crashfs.Op) *Step {
	st := &Step{ID: m.steps, Takes: m.takes, Sync: op.Kind == crashfs.OpSync}
	for i, l := range layouts {
		if op.Name != l.name {
			continue
		}
		st.File = i
		if op.Kind == crashfs.OpWrite && int(op.Off) >= l.first {
			st.First = (int(op.Off) - l.first) / l.size
			st.Count = (op.Len + l.size - 1) / l.size
		}
	}
	return st
}

// contents returns what a file holds now, and what it would hold if the power
// went out and took everything with it that is not synced.
func (d *disk) contents(name string) (now, kept []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now, _ = d.fs.ReadFile(name)
	kept, _ = d.fs.Restart(crashfs.Model{}).ReadFile(name)
	return now, kept
}

// examine compares the disk before and after a power cut: how much of the
// record that was being written is there, and which blocks are torn.
func (m *Machine) examine(before, after *disk) {
	m.scars = map[place]scar{}
	for i, l := range layouts {
		now, old := before.contents(l.name)
		if op, ok := before.underWay(); ok && op.Kind == crashfs.OpWrite && op.Name == l.name {
			now = overwrite(now, before.data, int(op.Off))
		}
		left, _ := after.contents(l.name)
		if i == 1 && m.hit.phase == logging {
			m.hit.size = len(now) - len(old)
			m.hit.landed = len(left) - len(old)
		}
		for b, lo := 0, l.first; lo < len(left); b, lo = b+1, lo+l.size {
			hi := lo + l.size
			if hi > len(left) {
				hi = len(left)
			}
			got := left[lo:hi]
			if hi-lo == l.size && (same(got, old, lo) || same(got, now, lo)) {
				continue
			}
			n := hi - lo
			if n == l.size && lo < len(now) {
				n = common(got, now[lo:])
			}
			m.scars[place{i, b}] = scar{part: 100 * n / l.size, data: string(got)}
			if i == 0 {
				m.hit.torn = append(m.hit.torn, b)
			}
		}
	}
}

// same reports whether file holds b at off.
func same(b, file []byte, off int) bool {
	return off+len(b) <= len(file) && bytes.Equal(b, file[off:off+len(b)])
}

// common returns how many bytes a and b have in common at the start.
func common(a, b []byte) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// overwrite returns b with data written at off.
func overwrite(b, data []byte, off int) []byte {
	if n := off + len(data) - len(b); n > 0 {
		b = append(b, make([]byte, n)...)
	}
	copy(b[off:], data)
	return b
}
