package playground

import (
	"strings"

	"github.com/retgere5/emberdb"
	"github.com/retgere5/emberdb/pkg/sql"
)

// Output is what one statement of a script gives back.
type Output struct {
	SQL     string
	Columns []string // of a SELECT or EXPLAIN
	Rows    [][]interface{}
	Note    string // what became of any other statement
	Err     error
}

// Run runs the statements of a script one after another, up to the first one
// that fails. Outside of BEGIN and COMMIT every statement is a transaction of
// its own. A script that only reads never waits for the bank; one that writes
// waits for its turn. The error is about the script as a whole: it is not SQL,
// and nothing ran.
func (m *Machine) Run(script string) ([]Output, error) {
	stmts, err := sql.ParseAll(script)
	if err != nil {
		return nil, err
	}
	d, err := m.enter()
	if err != nil {
		return nil, err
	}
	defer m.leave()
	for _, st := range stmts {
		if !reads(st) {
			m.turn.Lock()
			defer m.turn.Unlock()
			break
		}
	}
	c := &console{m: m, c: d.Conn()}
	defer c.c.Close()
	var out []Output
	texts := split(script)
	for i, st := range stmts {
		o := Output{SQL: texts[i]}
		res, err := c.run(st, texts[i])
		if err != nil {
			o.Err = m.blame(err)
			return append(out, o), nil
		}
		o.Columns, o.Rows, o.Note = res.Columns, res.Rows, note(st, res)
		out = append(out, o)
	}
	if c.open {
		out = append(out, Output{SQL: "ROLLBACK", Note: "The script ended inside a transaction, so it was rolled back"})
	}
	return out, nil
}

// split cuts a script that has been parsed into the texts of its statements.
func split(script string) []string {
	toks, err := sql.Tokenize(script)
	if err != nil {
		return nil
	}
	var texts []string
	start := -1 // of the statement, once it has begun
	line, col := 1, 1
	for i, r := range script + "\n" {
		if len(toks) > 0 && toks[0].Line == line && toks[0].Col == col {
			switch t := toks[0]; {
			case t.Kind == sql.TokEOF || t.Kind == sql.TokOp && t.Text == ";":
				if start >= 0 {
					texts = append(texts, strings.TrimSpace(script[start:i]))
				}
				start = -1
			case start < 0:
				start = i
			}
			toks = toks[1:]
		}
		if r == '\n' {
			line, col = line+1, 1
		} else {
			col++
		}
	}
	return texts
}

func reads(st sql.Stmt) bool {
	switch st.(type) {
	case *sql.Select, *sql.Explain:
		return true
	}
	return false
}

func note(st sql.Stmt, res *emberdb.Result) string {
	switch st.(type) {
	case *sql.Insert, *sql.Update, *sql.Delete:
		if res.RowsAffected == 1 {
			return "1 row changed"
		}
		return comma(int64(res.RowsAffected)) + " rows changed"
	case *sql.Select, *sql.Explain:
		if len(res.Rows) == 1 {
			return "1 row"
		}
		return comma(int64(len(res.Rows))) + " rows"
	}
	return "Done"
}

// console runs the statements of one script.
type console struct {
	m      *Machine
	c      *emberdb.Conn
	open   bool // between BEGIN and COMMIT
	writes bool // the open transaction has changed something
}

func (c *console) run(st sql.Stmt, text string) (*emberdb.Result, error) {
	switch st.(type) {
	case *sql.Begin:
		res, err := c.c.Exec(text)
		if err == nil {
			c.open, c.writes = true, false
		}
		return res, err
	case *sql.Rollback:
		c.open = false
		return c.c.Exec(text)
	case *sql.Commit:
		if c.open && c.writes {
			c.open = false
			return &emberdb.Result{}, c.m.commit(c.c, change{})
		}
		c.open = false
		return c.c.Exec(text)
	}
	if c.open || reads(st) {
		res, err := c.c.Exec(text)
		if err == nil && !reads(st) {
			c.writes = true
		}
		return res, err
	}
	if _, err := c.c.Exec("BEGIN"); err != nil {
		return nil, err
	}
	res, err := c.c.Exec(text)
	if err != nil {
		c.c.Exec("ROLLBACK")
		return nil, err
	}
	return res, c.m.commit(c.c, change{})
}
