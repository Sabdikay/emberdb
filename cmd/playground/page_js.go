package main

import (
	"strconv"
	"syscall/js"
	"time"

	"github.com/retgere5/emberdb/internal/playground"
)

// In the browser this program is the machine behind the page. It gives the
// page one object, emberdb, with these functions:
//
//	start(watch)       a new machine; watch is called whenever state() may have changed
//	state()            what there is to see now
//	work(rest)         open the bank, with a pause of rest milliseconds before each transfer
//	cut()              cut the power
//	on()               turn it back on
//	run(sql)           run a script
//	torture(n, watch)  cut the power n times on a second machine
//
// All but state and work return a promise.
func main() {
	var m *playground.Machine
	js.Global().Set("emberdb", map[string]interface{}{
		"start": async(func(args []js.Value) interface{} {
			if m != nil {
				m.Cut()
			}
			fresh, err := playground.New(time.Now().UnixNano(), func() { args[0].Invoke() })
			if err != nil {
				return err.Error()
			}
			m = fresh
			return nil
		}),
		"state": js.FuncOf(func(js.Value, []js.Value) interface{} { return state(m.State()) }),
		"work": js.FuncOf(func(_ js.Value, args []js.Value) interface{} {
			go m.Work(time.Duration(args[0].Int()) * time.Millisecond)
			return nil
		}),
		"cut": async(func([]js.Value) interface{} { m.Cut(); return nil }),
		"on":  async(func([]js.Value) interface{} { m.Start(); return nil }),
		"run": async(func(args []js.Value) interface{} { return run(m, args[0].String()) }),
		"torture": async(func(args []js.Value) interface{} {
			return torture(args[0].Int(), args[1])
		}),
	})
	select {}
}

// async makes a function for the page that returns a promise. fn runs in a
// goroutine of its own, because a function the page calls must not wait: the
// browser stands still until it returns.
func async(fn func(args []js.Value) interface{}) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) interface{} {
		var executor js.Func
		executor = js.FuncOf(func(_ js.Value, p []js.Value) interface{} {
			resolve := p[0]
			go func() {
				resolve.Invoke(fn(args))
				executor.Release()
			}()
			return nil
		})
		return js.Global().Get("Promise").New(executor)
	})
}

func state(s playground.State) interface{} {
	latest := []interface{}{}
	for i := range s.Latest {
		latest = append(latest, transfer(&s.Latest[i]))
	}
	files := []interface{}{}
	for _, f := range s.Files {
		blocks := []interface{}{}
		for _, b := range f.Blocks {
			blocks = append(blocks, map[string]interface{}{"kept": b.Kept, "part": b.Part})
		}
		files = append(files, map[string]interface{}{"name": f.Name, "blocks": blocks})
	}
	var step interface{}
	if st := s.Step; st != nil {
		step = map[string]interface{}{
			"id": st.ID, "file": st.File, "sync": st.Sync,
			"first": st.First, "count": st.Count, "takes": st.Takes.Milliseconds(),
		}
	}
	return map[string]interface{}{
		"power":     []interface{}{"off", "starting", "on"}[s.Power],
		"cuts":      s.Cuts,
		"transfers": s.Transfers,
		"latest":    latest,
		"running":   transfer(s.Running),
		"doing":     s.Doing,
		"stuck":     s.Stuck,
		"files":     files,
		"step":      step,
		"cut":       s.Cut,
		"verdict":   s.Verdict,
		"broken":    s.Broken,
	}
}

func transfer(t *playground.Transfer) interface{} {
	if t == nil {
		return nil
	}
	return map[string]interface{}{"id": t.ID, "payer": t.Payer, "payee": t.Payee, "amount": t.Amount}
}

// shownRows is how many rows of a result the page gets.
const shownRows = 200

// run returns the outputs of a script, or the error that kept it from running
// as a string.
func run(m *playground.Machine, script string) interface{} {
	out, err := m.Run(script)
	if err != nil {
		return err.Error()
	}
	outputs := []interface{}{}
	for _, o := range out {
		if len(o.Rows) > shownRows {
			o.Rows = o.Rows[:shownRows]
			o.Note += ", the first " + strconv.Itoa(shownRows) + " are shown"
		}
		v := map[string]interface{}{"sql": o.SQL, "note": o.Note}
		if o.Err != nil {
			v["error"] = o.Err.Error()
		}
		if o.Columns != nil {
			v["columns"], v["rows"] = list(o.Columns), rows(o.Rows)
		}
		outputs = append(outputs, v)
	}
	return outputs
}

func list(s []string) []interface{} {
	out := []interface{}{}
	for _, v := range s {
		out = append(out, v)
	}
	return out
}

// rows makes an INTEGER a number of the page. One a number cannot hold
// exactly becomes a BigInt.
func rows(in [][]interface{}) []interface{} {
	const exact = 1 << 53
	out := []interface{}{}
	for _, row := range in {
		r := []interface{}{}
		for _, v := range row {
			if n, ok := v.(int64); ok && (n > exact || n < -exact) {
				v = js.Global().Call("BigInt", strconv.FormatInt(n, 10))
			}
			r = append(r, v)
		}
		out = append(out, r)
	}
	return out
}

// torture cuts the power n times. It lets the page draw now and then, which
// it can only do while every goroutine waits.
func torture(n int, watch js.Value) interface{} {
	tell := func(t playground.Tally, err error) interface{} {
		v := map[string]interface{}{
			"cuts": t.Cuts, "recoveries": t.Recoveries, "confirmed": t.Confirmed, "kept": t.Kept,
		}
		if err != nil {
			v["error"] = err.Error()
		}
		return v
	}
	drawn := time.Now()
	t, err := playground.Torture(n, time.Now().UnixNano(), func(t playground.Tally) {
		if time.Since(drawn) > 30*time.Millisecond {
			watch.Invoke(tell(t, nil))
			time.Sleep(time.Millisecond)
			drawn = time.Now()
		}
	})
	return tell(t, err)
}
