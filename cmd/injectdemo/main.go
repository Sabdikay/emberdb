// Command injectdemo logs in to a small database twice with the name it is
// given: first with the name pasted into the SQL, then with the name as a
// parameter. Each time it prints the statement the way the parser read it.
// That is where an injection shows: a pasted name can change the statement
// itself, and a parameter cannot.
//
//	go run ./cmd/injectdemo "ada' OR 'x' = 'x"
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/retgere5/emberdb"
	"github.com/retgere5/emberdb/pkg/sql"
)

func main() {
	name := "ada' OR 'x' = 'x"
	if len(os.Args) > 1 {
		name = strings.Join(os.Args[1:], " ")
	}
	if err := demo(os.Stdout, name); err != nil {
		fmt.Fprintln(os.Stderr, "injectdemo:", err)
		os.Exit(1)
	}
}

func demo(out io.Writer, name string) error {
	dir, err := os.MkdirTemp("", "injectdemo")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	d, err := emberdb.Open(filepath.Join(dir, "users.db"))
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.ExecScript(`
		CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL, pin INTEGER NOT NULL);
		INSERT INTO users (name, pin) VALUES ('ada', 4071), ('grace', 9265)`); err != nil {
		return err
	}
	fmt.Fprintf(out, "Someone logs in with the wrong PIN, 0, and the name\n\n    %s\n", name)
	login(out, d, "Pasted into the SQL", "SELECT id, name FROM users WHERE name = '"+name+"' AND pin = 0")
	login(out, d, "As a parameter", "SELECT id, name FROM users WHERE name = ? AND pin = 0", name)
	return nil
}

// login runs a query and prints what the parser read and what came back.
func login(out io.Writer, d *emberdb.DB, how, query string, args ...interface{}) {
	fmt.Fprintf(out, "\n%s, the parser reads\n\n    ", how)
	st, err := sql.Parse(query)
	if err != nil {
		fmt.Fprintf(out, "%v\n\nand nothing runs.\n", err)
		return
	}
	fmt.Fprintf(out, "%s\n\n", st)
	res, err := d.Exec(query, args...)
	switch {
	case err != nil:
		fmt.Fprintf(out, "and it fails: %v\n", err)
	case len(res.Rows) == 0:
		fmt.Fprintln(out, "and it finds nobody.")
	default:
		var names []string
		for _, row := range res.Rows {
			names = append(names, row[1].(string))
		}
		fmt.Fprintf(out, "and it lets in %s.\n", strings.Join(names, " and "))
	}
}
