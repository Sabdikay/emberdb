package main

import (
	"strings"
	"syscall/js"
	"testing"
	"time"
)

// TestPage uses the program the way the page does. It needs GOOS=js,
// GOARCH=wasm and Node; CONTRIBUTING.md has the command.
func TestPage(t *testing.T) {
	go main()
	// The page calls the program only after it has gone idle once. Wait for
	// that without a timer: before Go 1.23, a timer that ends at that very
	// moment makes the program go idle in the middle of its next callback, and
	// it crashes.
	await(js.Global().Get("Promise").Call("resolve"))
	emberdb := js.Global().Get("emberdb")
	call := func(name string, args ...interface{}) js.Value {
		return await(emberdb.Call(name, args...))
	}
	state := func() js.Value { return emberdb.Call("state") }

	watched := 0
	watch := js.FuncOf(func(js.Value, []js.Value) interface{} { watched++; return nil })
	if err := call("start", watch); !err.IsNull() {
		t.Fatal(err)
	}
	s := state()
	if p, n := s.Get("power").String(), s.Get("latest").Length(); p != "on" || n == 0 {
		t.Fatalf("at the start the power is %s, and %d transfers are shown", p, n)
	}
	if n := s.Get("files").Index(0).Get("blocks").Length(); n < 10 {
		t.Errorf("the database file has %d blocks", n)
	}

	first := s.Get("transfers").Int()
	emberdb.Call("work", 1)
	written := false
	for i := 0; i < 1000 && state().Get("transfers").Int() == first; i++ {
		if step := state().Get("step"); !step.IsNull() && step.Get("count").Int() > 0 {
			written = true
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := state().Get("transfers").Int(); n == first || !written || watched == 0 {
		t.Fatalf("%d transfers after %d, one seen being written: %v, watch called %d times", n, first, written, watched)
	}

	call("cut")
	if s := state(); s.Get("power").String() != "off" || s.Get("cut").String() == "" {
		t.Errorf("after the cut the power is %s, and it hit %q", s.Get("power"), s.Get("cut"))
	}
	if err := call("run", "SELECT * FROM accounts"); err.Type() != js.TypeString {
		t.Errorf("without power a script returns %v", err)
	}
	call("on")
	if s := state(); s.Get("power").String() != "on" || s.Get("broken").Bool() || s.Get("verdict").String() == "" {
		t.Errorf("after recovery the power is %s, broken is %v, and the verdict is %q", s.Get("power"), s.Get("broken"), s.Get("verdict"))
	}

	out := call("run", `CREATE TABLE big (n INTEGER);
		INSERT INTO big VALUES (9007199254740993);
		SELECT n FROM big;
		SELECT * FROM transfers;
		SELECT * FROM nowhere;`)
	if out.Type() != js.TypeObject || out.Length() != 5 {
		t.Fatalf("the script returns %v", out)
	}
	if n := js.Global().Get("String").Invoke(out.Index(2).Get("rows").Index(0).Index(0)).String(); n != "9007199254740993" {
		t.Errorf("2^53 + 1 arrives as %s", n)
	}
	many := out.Index(3)
	if n, note := many.Get("rows").Length(), many.Get("note").String(); n != shownRows || !strings.Contains(note, "the first 200 are shown") {
		t.Errorf("the page gets %d rows with the note %q", n, note)
	}
	if err := out.Index(4).Get("error"); err.IsUndefined() || !strings.Contains(err.String(), "nowhere") {
		t.Errorf("a table that is not there gives the error %v", err)
	}

	told := 0
	tally := call("torture", 100, js.FuncOf(func(js.Value, []js.Value) interface{} { told++; return nil }))
	if n := tally.Get("cuts").Int(); n != 100 || !tally.Get("error").IsUndefined() || told == 0 {
		t.Errorf("100 cuts end after %d with the error %v, and the page was told %d times", n, tally.Get("error"), told)
	}
}

// await waits for a promise.
func await(promise js.Value) js.Value {
	done := make(chan js.Value, 1)
	then := js.FuncOf(func(_ js.Value, args []js.Value) interface{} {
		done <- args[0]
		return nil
	})
	defer then.Release()
	promise.Call("then", then)
	return <-done
}
