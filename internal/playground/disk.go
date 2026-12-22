package playground

import (
	"sync"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
	"github.com/retgere5/emberdb/pkg/vfs"
)

// A disk is a file system in memory on which every change takes a while, so
// that the power can go out in the middle of one. Package crashfs decides
// what is left after that. Unlike crashfs it can be used by several
// goroutines.
type disk struct {
	pace  func(crashfs.Op) time.Duration // how long an operation takes
	watch func()                         // called when an operation starts and when it ends

	off chan struct{} // closed when the power goes out

	mu   sync.Mutex // guards the fields below; not held while an operation waits
	fs   *crashfs.FS
	dead bool
	now  *crashfs.Op // the operation under way; after a cut, the one it hit
	data []byte      // if a cut hit a write, what it was writing
}

func newDisk(fs *crashfs.FS, pace func(crashfs.Op) time.Duration, watch func()) *disk {
	if watch == nil {
		watch = func() {}
	}
	return &disk{pace: pace, watch: watch, off: make(chan struct{}), fs: fs}
}

// powerOff cuts the power. An operation that is under way becomes the crash
// point, and everything after it fails.
func (d *disk) powerOff() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.dead {
		d.dead = true
		close(d.off)
	}
}

// left returns what the disk holds after a power cut. What became of data
// that was not synced depends on the seed.
func (d *disk) left(seed int64) *crashfs.FS {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.fs.Restart(crashfs.Model{Unsynced: crashfs.RandomUnsynced, Tear: true, Seed: seed})
}

// underWay returns the operation under way, if there is one.
func (d *disk) underWay() (crashfs.Op, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.now == nil {
		return crashfs.Op{}, false
	}
	return *d.now, true
}

// change runs an operation that changes the disk: it takes its time and then
// happens. If the power goes out in the meantime, this is the operation that
// was cut short.
func (d *disk) change(op crashfs.Op, data []byte, act func() error) error {
	d.mu.Lock()
	if d.dead {
		d.mu.Unlock()
		return crashfs.ErrCrashed
	}
	d.now = &op
	d.mu.Unlock()
	takes := d.pace(op)
	d.watch()
	if takes > 0 {
		timer := time.NewTimer(takes)
		select {
		case <-timer.C:
		case <-d.off:
			timer.Stop()
		}
	}
	d.mu.Lock()
	if d.dead {
		d.fs.CrashAfter(1)
		d.data = append([]byte(nil), data...)
	} else {
		d.now = nil
	}
	err := act()
	d.mu.Unlock()
	d.watch()
	return err
}

// look runs something that changes nothing and takes no time.
func (d *disk) look(act func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dead {
		return crashfs.ErrCrashed
	}
	return act()
}

func (d *disk) OpenFile(name string) (vfs.File, bool, error) {
	f := &file{d: d, name: name}
	var created bool
	err := d.look(func() (err error) {
		f.f, created, err = d.fs.OpenFile(name)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return f, created, nil
}

func (d *disk) SyncDir(dir string) error {
	return d.change(crashfs.Op{Kind: crashfs.OpSyncDir, Name: dir}, nil, func() error {
		return d.fs.SyncDir(dir)
	})
}

func (d *disk) Remove(name string) error {
	return d.change(crashfs.Op{Kind: crashfs.OpRemove, Name: name}, nil, func() error {
		return d.fs.Remove(name)
	})
}

// file is an open file on a disk.
type file struct {
	d    *disk
	name string
	f    vfs.File
}

func (f *file) ReadAt(p []byte, off int64) (n int, err error) {
	err = f.d.look(func() (err error) {
		n, err = f.f.ReadAt(p, off)
		return err
	})
	return n, err
}

func (f *file) WriteAt(p []byte, off int64) (n int, err error) {
	err = f.d.change(crashfs.Op{Kind: crashfs.OpWrite, Name: f.name, Off: off, Len: len(p)}, p, func() (err error) {
		n, err = f.f.WriteAt(p, off)
		return err
	})
	return n, err
}

func (f *file) Truncate(size int64) error {
	return f.d.change(crashfs.Op{Kind: crashfs.OpTruncate, Name: f.name, Off: size}, nil, func() error {
		return f.f.Truncate(size)
	})
}

func (f *file) Sync() error {
	return f.d.change(crashfs.Op{Kind: crashfs.OpSync, Name: f.name}, nil, f.f.Sync)
}

func (f *file) Size() (n int64, err error) {
	err = f.d.look(func() (err error) {
		n, err = f.f.Size()
		return err
	})
	return n, err
}

func (f *file) Lock() error  { return f.d.look(f.f.Lock) }
func (f *file) Close() error { return f.d.look(f.f.Close) }
