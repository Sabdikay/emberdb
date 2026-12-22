package db

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"

	"github.com/retgere5/emberdb/internal/crashfs"
	"github.com/retgere5/emberdb/pkg/pager"
)

func TestPageCache(t *testing.T) {
	c := newPageCache(2)
	want := func(id pager.PageID, seq uint64, data string) {
		t.Helper()
		if got := string(c.get(id, seq)); got != data {
			t.Fatalf("get(%d, %d) = %q, want %q", id, seq, got, data)
		}
	}
	c.put(1, inFile, pager.Page("a"))
	c.put(2, 5, pager.Page("b"))
	want(1, inFile, "a")
	want(1, 5, "") // another image of the page, not this one
	want(2, inFile, "")

	// Page 1 was used last, so page 2 makes room for page 3.
	c.put(3, inFile, pager.Page("c"))
	want(2, 5, "")
	want(1, inFile, "a")
	want(3, inFile, "c")

	// A newer image takes the place of an older one, never the other way.
	c.put(1, 7, pager.Page("a7"))
	want(1, 7, "a7")
	want(1, inFile, "")
	c.put(1, 4, pager.Page("a4"))
	want(1, 7, "a7")

	// A checkpoint copies images into the file. One that is older than the
	// cached image leaves it alone; the cached image itself is then the one
	// in the file; and a newer one makes the cached image out of date.
	c.copied(1, 6)
	want(1, 7, "a7")
	c.copied(1, 7)
	want(1, 7, "")
	want(1, inFile, "a7")
	c.copied(1, 9)
	want(1, inFile, "")
	c.copied(8, 9) // not in the cache at all

	none := newPageCache(0)
	none.put(1, inFile, pager.Page("a"))
	if p := none.get(1, inFile); p != nil {
		t.Fatalf("a cache of no pages kept %q", p)
	}
}

// TestCacheMatchesFiles runs random transactions and checkpoints while read
// transactions come and go. After every step it reads a few random pages of
// the snapshots in use twice, through the cache and past it, and compares the
// two. That catches an image kept too long, and code that changes a page the
// cache shares. It reads only a few pages at a time because reading them all
// through the small cache would push out the very images it is looking for.
func TestCacheMatchesFiles(t *testing.T) {
	for _, size := range []int64{0, 24 * 128} {
		t.Run(fmt.Sprintf("size%d", size), func(t *testing.T) {
			d := openTest(t, crashfs.New(), memPath, Options{PageSize: 128, CheckpointSize: 4096, CacheSize: size})
			defer d.Close()
			rng := rand.New(rand.NewSource(6))
			var readers []*Tx
			for step := 0; step < 4000; step++ {
				switch op := rng.Intn(12); {
				case op == 0 && len(readers) < 4:
					tx, err := d.BeginRead()
					if err != nil {
						t.Fatal(err)
					}
					readers = append(readers, tx)
				case op == 1 && len(readers) > 0:
					i := rng.Intn(len(readers))
					readers[i].Rollback()
					readers = append(readers[:i], readers[i+1:]...)
				case op == 2:
					if err := d.Checkpoint(); err != nil {
						t.Fatal(err)
					}
				default:
					tx, err := d.Begin()
					if err != nil {
						t.Fatal(err)
					}
					for n := 1 + rng.Intn(6); n > 0; n-- {
						k := []byte(fmt.Sprintf("k%03d", rng.Intn(120)))
						if rng.Intn(3) == 0 {
							_, err = tx.Delete(k)
						} else {
							err = tx.Put(k, []byte(fmt.Sprintf("v%d", step)))
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					if rng.Intn(5) == 0 {
						err = tx.Rollback()
					} else {
						err = tx.Commit()
					}
					if err != nil {
						t.Fatal(err)
					}
				}

				snaps := []snapshot{d.latest}
				for _, tx := range readers {
					snaps = append(snaps, tx.snap)
				}
				for i := 0; i < 8; i++ {
					s := snaps[rng.Intn(len(snaps))]
					id := pager.PageID(rng.Intn(s.pageCount))
					cached, err := d.readPage(id, s.seq, true)
					if err != nil {
						t.Fatal(err)
					}
					stored, err := d.readPage(id, s.seq, false)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(cached, stored) {
						t.Fatalf("step %d: page %d of commit %d differs between the cache and the files", step, id, s.seq)
					}
				}
			}
			for _, tx := range readers {
				tx.Rollback()
			}
			if err := d.Check(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A reader on an old snapshot can put the image from before a commit into the
// cache. Once a checkpoint has replaced that image in the file, nobody may be
// given it any more.
func TestCacheForgetsReplacedImage(t *testing.T) {
	d := openTest(t, crashfs.New(), memPath, Options{PageSize: 128, CacheSize: 8 * 128})
	defer d.Close()
	for i := 0; i < 80; i++ {
		mustPut(t, d, fmt.Sprintf("k%02d", i), "old")
	}
	if err := d.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	reader, err := d.BeginRead()
	if err != nil {
		t.Fatal(err)
	}
	mustPut(t, d, "k05", "new")
	dump(t, d) // reads more pages than fit, which pushes the new image out
	if v, _, err := reader.Get([]byte("k05")); err != nil || string(v) != "old" {
		t.Fatalf("the old reader sees %q, %v", v, err)
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := d.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if v, _, err := d.Get([]byte("k05")); err != nil || string(v) != "new" {
		t.Fatalf("after the checkpoint: %q, %v, want the new value", v, err)
	}
}

func TestCacheSavesReads(t *testing.T) {
	reads := func(cacheSize int64) int {
		fs := crashfs.New()
		d := openTest(t, fs, memPath, Options{PageSize: 128, CacheSize: cacheSize})
		defer d.Close()
		for i := 0; i < 50; i++ {
			mustPut(t, d, fmt.Sprintf("k%02d", i), "v")
		}
		if err := d.Checkpoint(); err != nil {
			t.Fatal(err)
		}
		n := 0
		fs.FailWhen(func(op crashfs.Op) bool {
			if op.Kind == crashfs.OpRead {
				n++
			}
			return false
		}, nil)
		if len(dump(t, d)) != 50 {
			t.Fatal("the scan missed keys")
		}
		return n
	}
	if n := reads(0); n != 0 {
		t.Errorf("a scan of pages that commits had just written took %d reads, want none", n)
	}
	if n := reads(-1); n == 0 {
		t.Error("a scan without a cache read nothing from the files")
	}
}

// Check is there to find damage in the files, so a good copy of a page in the
// cache must not hide it.
func TestCheckReadsTheFiles(t *testing.T) {
	d, fs := memDB(t, 128)
	defer d.Close()
	for i := 0; i < 30; i++ {
		mustPut(t, d, fmt.Sprintf("k%02d", i), "v")
	}
	if err := d.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if err := d.Check(); err != nil {
		t.Fatalf("Check of a good database: %v", err)
	}
	f, _, err := fs.OpenFile(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xee}, int64(d.latest.root)*128); err != nil {
		t.Fatal(err)
	}
	if got := len(dump(t, d)); got != 30 {
		t.Fatalf("a scan from the cache found %d keys, want 30", got)
	}
	if err := d.Check(); err == nil {
		t.Fatal("Check did not see the damaged root page in the file")
	}
}

// What Get and Scan hand out belongs to the caller. Changing it must not
// change the page it came from, which other readers and the next write use.
func TestCallersOwnTheirSlices(t *testing.T) {
	d, _ := memDB(t, 128)
	defer d.Close()
	for i := 0; i < 20; i++ {
		mustPut(t, d, fmt.Sprintf("k%02d", i), fmt.Sprintf("value%d", i))
	}
	want := dump(t, d)
	scribble := func(b []byte) {
		for i := range b {
			b[i] = '!'
		}
		_ = append(b, "!!!!"...)
	}
	each := func(k, v []byte) bool {
		scribble(k)
		scribble(v)
		return true
	}
	v, _, err := d.Get([]byte("k03"))
	if err != nil {
		t.Fatal(err)
	}
	scribble(v)
	if err := d.Scan(each); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(func(tx *Tx) error {
		v, _, err := tx.Get([]byte("k07"))
		if err != nil {
			return err
		}
		scribble(v)
		if err := tx.ScanFrom([]byte("k05"), each); err != nil {
			return err
		}
		return tx.Put([]byte("k99"), []byte("new")) // writes a page the scan went over
	}); err != nil {
		t.Fatal(err)
	}
	want["k99"] = "new"
	if got := dump(t, d); !sameMap(got, want) {
		t.Fatalf("after changing the slices: %v, want %v", got, want)
	}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
}
