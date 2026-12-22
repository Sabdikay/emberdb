package emberdb

import (
	"path/filepath"
	"testing"

	"github.com/retgere5/emberdb/pkg/db"
)

// FuzzDamagedEntries changes one entry of the store under the SQL layer: a
// table's schema, a row or an index entry. Every statement may fail on it,
// but none may panic.
func FuzzDamagedEntries(f *testing.F) {
	type entry struct{ key, value []byte }
	var good []entry
	d, err := Open(filepath.Join(f.TempDir(), "good.db"))
	if err != nil {
		f.Fatal(err)
	}
	if err := d.ExecScript(`
		CREATE TABLE a (id INTEGER PRIMARY KEY, s TEXT NOT NULL, n INTEGER);
		CREATE INDEX a_s ON a (s);
		CREATE UNIQUE INDEX a_n ON a (n);
		INSERT INTO a VALUES (1, 'x', 10), (2, 'y', NULL), (3, 'x', -5);
		CREATE TABLE b (k TEXT PRIMARY KEY, v TEXT);
		INSERT INTO b VALUES ('one', 'first'), ('two', NULL);
		CREATE TABLE c (n INTEGER);
		CREATE INDEX c_n ON c (n);
		INSERT INTO c VALUES (7), (8);
	`); err != nil {
		f.Fatal(err)
	}
	if err := d.kv.Scan(func(k, v []byte) bool {
		good = append(good, entry{k, v})
		return true
	}); err != nil {
		f.Fatal(err)
	}
	if err := d.Close(); err != nil {
		f.Fatal(err)
	}
	statements := []string{
		"SELECT * FROM a", "SELECT * FROM b", "SELECT * FROM c",
		"SELECT s, count(*), sum(n), min(n), max(s) FROM a GROUP BY s HAVING count(*) > 0 ORDER BY 2",
		"SELECT * FROM a WHERE s = 'x' ORDER BY n", "SELECT * FROM a WHERE n BETWEEN -9 AND 99",
		"SELECT * FROM a WHERE id IN (1, 2)", "SELECT upper(v) || k FROM b WHERE k >= 'one'", "SELECT * FROM c WHERE n > 7",
		"INSERT INTO a (s, n) VALUES ('new', 11)", "INSERT INTO b VALUES ('three', 'x')", "INSERT INTO c VALUES (9)",
		"UPDATE a SET n = n + 1", "UPDATE a SET id = id + 100, s = s || '!' WHERE id < 3", "UPDATE b SET k = v WHERE k = 'one'", "UPDATE c SET n = 0 - n",
		"DELETE FROM a WHERE n = 11", "DELETE FROM b WHERE v = 'first'", "DELETE FROM c WHERE n < 0",
		"CREATE INDEX b_v ON b (v)", "CREATE TABLE new (x INTEGER)", "DROP INDEX a_s",
		"DROP TABLE a", "DROP TABLE b", "DROP TABLE c",
	}

	for i, e := range good {
		f.Add(uint8(i), true, e.key)
		f.Add(uint8(i), false, e.value)
	}
	f.Fuzz(func(t *testing.T, which uint8, inKey bool, data []byte) {
		kv, err := db.Open(filepath.Join(t.TempDir(), "bad.db"), &db.Options{NoSync: true})
		if err != nil {
			t.Fatal(err)
		}
		d := &DB{kv: kv}
		defer d.Close()
		if err := kv.Update(func(tx *db.Tx) error {
			for i, e := range good {
				if i == int(which)%len(good) {
					if inKey {
						e.key = data
					} else {
						e.value = data
					}
				}
				if err := tx.Put(e.key, e.value); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return // too large for an entry
		}
		for _, q := range statements {
			d.Exec(q)
		}
		for _, name := range []string{"a", "b", "c"} {
			d.Schema(name)
		}
		if _, err := d.Tables(); err == nil {
			if err := kv.Check(); err != nil {
				t.Fatalf("the statements broke the tree: %v", err)
			}
		}
	})
}
