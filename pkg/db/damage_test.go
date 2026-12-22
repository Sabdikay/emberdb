package db

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/retgere5/emberdb/internal/crashfs"
)

// damagedFiles returns the bytes of a small database with a tree of three
// levels and a free list, and of the log next to it.
func damagedFiles(t testing.TB) (file, log []byte) {
	t.Helper()
	fs := crashfs.New()
	d, err := Open(memPath, &Options{PageSize: 128, CheckpointSize: 1 << 30, FS: fs})
	if err != nil {
		t.Fatal(err)
	}
	put := func(from, to int, v string) {
		if err := d.Update(func(tx *Tx) error {
			for i := from; i < to; i++ {
				if err := tx.Put([]byte(fmt.Sprintf("k%03d", i)), []byte(v)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	put(0, 150, "first")
	if err := d.Update(func(tx *Tx) error {
		for i := 40; i < 90; i++ {
			if _, err := tx.Delete([]byte(fmt.Sprintf("k%03d", i))); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	put(100, 110, "second") // stays in the log
	file, _ = fs.ReadFile(memPath)
	log, _ = fs.ReadFile(memPath + ".wal")
	return append([]byte(nil), file...), append([]byte(nil), log...)
}

// FuzzDamagedFile changes bytes of a database file, opens it and uses it.
// Every call may fail, but none may panic or go on forever.
func FuzzDamagedFile(f *testing.F) {
	file, log := damagedFiles(f)
	pages := len(file) / 128
	f.Add([]byte{}, true)
	for p := 0; p < pages; p++ {
		f.Add([]byte{byte(p), 0, 1, byte(p), 3, byte(p)}, false)
	}
	f.Fuzz(func(t *testing.T, patch []byte, withLog bool) {
		b := append([]byte(nil), file...)
		for ; len(patch) >= 3; patch = patch[3:] {
			b[int(patch[0])%pages*128+int(patch[1])%128] = patch[2]
		}
		fs := crashfs.New()
		fs.WriteFile(memPath, b)
		if withLog {
			fs.WriteFile(memPath+".wal", log)
		}
		d, err := Open(memPath, &Options{FS: fs})
		if err != nil {
			return
		}
		defer d.Close()
		n := 0
		count := func(k, v []byte) bool {
			if n++; n > 10000 {
				t.Fatal("a scan of a damaged file does not end")
			}
			return true
		}
		d.Scan(count)
		d.Check()
		for i := 0; i < 150; i += 7 {
			k := []byte(fmt.Sprintf("k%03d", i))
			d.Get(k)
			d.Put(k, bytes.Repeat([]byte("x"), i%30))
			d.Delete([]byte(fmt.Sprintf("k%03d", i+1)))
		}
		d.Checkpoint()
	})
}
