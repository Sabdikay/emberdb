package main

import (
	"strings"
	"testing"
)

func TestDemo(t *testing.T) {
	const asParameter = `As a parameter, the parser reads

    SELECT id, name FROM users WHERE ((name = ?) AND (pin = 0))

and it finds nobody.
`
	for name, pasted := range map[string]string{
		"ada": `    SELECT id, name FROM users WHERE ((name = 'ada') AND (pin = 0))

and it finds nobody.
`,
		"ada' OR 'x' = 'x": `    SELECT id, name FROM users WHERE ((name = 'ada') OR (('x' = 'x') AND (pin = 0)))

and it lets in ada.
`,
		"' OR 1 = 1 --": `    SELECT id, name FROM users WHERE ((name = '') OR (1 = 1))

and it lets in ada and grace.
`,
		"O'Brien": `    line 1, column 49: unterminated string

and nothing runs.
`,
	} {
		var out strings.Builder
		if err := demo(&out, name); err != nil {
			t.Fatal(err)
		}
		want := "Someone logs in with the wrong PIN, 0, and the name\n\n    " + name +
			"\n\nPasted into the SQL, the parser reads\n\n" + pasted + "\n" + asParameter
		if out.String() != want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, out.String(), want)
		}
	}
}
