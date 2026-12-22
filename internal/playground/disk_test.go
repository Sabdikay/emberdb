package playground

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/retgere5/emberdb/internal/crashfs"
	"github.com/retgere5/emberdb/pkg/vfs"
)

// openFile opens name on d and makes its directory entry durable.
func openFile(t *testing.T, d *disk, name string) vfs.File {
	t.Helper()
	f, _, err := d.OpenFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SyncDir("."); err != nil {
		t.Fatal(err)
	}
	return f
}

func write(t *testing.T, f vfs.File, data string, off int64) {
	t.Helper()
	if _, err := f.WriteAt([]byte(data), off); err != nil {
		t.Fatal(err)
	}
}

func contents(fs *crashfs.FS, name string) string {
	b, _ := fs.ReadFile(name)
	return string(b)
}

// TestDiskTakesItsTime checks that a change waits before it happens, and that
// a read does not wait for it.
func TestDiskTakesItsTime(t *testing.T) {
	waiting, goOn := make(chan crashfs.Op), make(chan struct{})
	slow := false
	d := newDisk(crashfs.New(), func(op crashfs.Op) time.Duration {
		if slow {
			waiting <- op
			<-goOn
		}
		return 0
	}, nil)
	f := openFile(t, d, "a")
	write(t, f, "old", 0)

	slow = true
	done := make(chan error)
	go func() {
		_, err := f.WriteAt([]byte("new"), 0)
		done <- err
	}()
	if op := <-waiting; op.Kind != crashfs.OpWrite || op.Name != "a" || op.Len != 3 {
		t.Errorf("the waiting operation is %+v", op)
	}
	b := make([]byte, 3)
	if _, err := f.ReadAt(b, 0); err != nil || string(b) != "old" {
		t.Errorf("a read during the write gives %q, %v; want the old contents", b, err)
	}
	close(goOn)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadAt(b, 0); err != nil || string(b) != "new" {
		t.Errorf("a read after the write gives %q, %v", b, err)
	}
}

// TestPowerOffWakesTheWriter cuts the power while a write that would take an
// hour is under way. The write must fail at once, and only a beginning of it
// may be on the disk.
func TestPowerOffWakesTheWriter(t *testing.T) {
	started := make(chan struct{})
	slow := false
	d := newDisk(crashfs.New(), func(op crashfs.Op) time.Duration {
		if !slow {
			return 0
		}
		close(started)
		return time.Hour
	}, nil)
	f := openFile(t, d, "a")
	write(t, f, "safe", 0)
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}

	slow = true
	data := bytes.Repeat([]byte("x"), 100)
	done := make(chan error)
	go func() {
		_, err := f.WriteAt(data, 4)
		done <- err
	}()
	<-started
	d.powerOff()
	select {
	case err := <-done:
		if !errors.Is(err, crashfs.ErrCrashed) {
			t.Errorf("the write ends with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the write still waits after the power went out")
	}

	lengths := map[int]bool{}
	for seed := int64(0); seed < 20; seed++ {
		got := contents(d.left(seed), "a")
		if len(got) < 4 || got[:4] != "safe" || len(got) >= 4+len(data) {
			t.Fatalf("seed %d leaves %q", seed, got)
		}
		lengths[len(got)] = true
	}
	if len(lengths) < 5 {
		t.Errorf("20 cuts tore the write in only %d places", len(lengths))
	}
}

// TestNothingWorksWithoutPower checks that a disk without power refuses
// everything, also when nothing was under way as it went out.
func TestNothingWorksWithoutPower(t *testing.T) {
	d := newDisk(crashfs.New(), atOnce, nil)
	f := openFile(t, d, "a")
	write(t, f, "safe", 0)
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	d.powerOff()
	d.powerOff() // a second time does nothing

	b := make([]byte, 4)
	_, readErr := f.ReadAt(b, 0)
	_, writeErr := f.WriteAt([]byte("late"), 0)
	_, sizeErr := f.Size()
	_, _, openErr := d.OpenFile("b")
	for what, err := range map[string]error{
		"read": readErr, "write": writeErr, "size": sizeErr, "open": openErr,
		"truncate": f.Truncate(0), "sync": f.Sync(), "lock": f.Lock(), "sync dir": d.SyncDir("."),
		"remove": d.Remove("a"),
	} {
		if !errors.Is(err, crashfs.ErrCrashed) {
			t.Errorf("%s without power gives error %v", what, err)
		}
	}
	if got := contents(d.left(1), "a"); got != "safe" {
		t.Errorf("the disk holds %q after the cut", got)
	}
}

// TestDiskTellsWhatItIsDoing checks the operation under way and the calls to
// watch at its start and its end.
func TestDiskTellsWhatItIsDoing(t *testing.T) {
	var seen []string
	var d *disk
	d = newDisk(crashfs.New(), atOnce, func() {
		if op, ok := d.underWay(); ok {
			seen = append(seen, op.Name)
		} else {
			seen = append(seen, "-")
		}
	})
	f, _, err := d.OpenFile("a")
	if err != nil {
		t.Fatal(err)
	}
	write(t, f, "x", 0)
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	if got := len(seen); got != 4 || seen[0] != "a" || seen[1] != "-" || seen[2] != "a" || seen[3] != "-" {
		t.Errorf("a write and a sync are seen as %q", seen)
	}
}
