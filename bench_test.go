package emberdb

import (
	"fmt"
	"path/filepath"
	"testing"
)

// BenchmarkSelect finds one row of a table of 20,000 in three ways: by its
// primary key, through an index, and by a scan of the whole table.
func BenchmarkSelect(b *testing.B) {
	const rows = 20_000
	d, err := Open(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	c := d.Conn()
	exec := func(q string, args ...interface{}) {
		if _, err := c.Exec(q, args...); err != nil {
			b.Fatalf("%s: %v", q, err)
		}
	}
	exec("BEGIN")
	exec("CREATE TABLE items (id INTEGER PRIMARY KEY, code INTEGER, name TEXT)")
	for i := 1; i <= rows; i++ {
		exec("INSERT INTO items VALUES (?, ?, ?)", i, rows-i+1, fmt.Sprintf("item %d", i))
	}
	exec("CREATE INDEX items_code ON items (code)")
	exec("COMMIT")

	for _, bm := range []struct{ name, query string }{
		{"PrimaryKey", "SELECT name FROM items WHERE id = ?"},
		{"Index", "SELECT name FROM items WHERE code = ?"},
		{"Scan", "SELECT name FROM items WHERE code + 0 = ?"},
	} {
		b.Run(bm.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				r, err := d.Exec(bm.query, 1+i*7919%rows)
				if err != nil || len(r.Rows) != 1 {
					b.Fatalf("%s: %v, %v", bm.query, r, err)
				}
			}
		})
	}
}
