// Package playground is what runs behind the page that shows emberdb in a
// browser: a computer with a database on its disk, a bank that keeps moving
// money in it, and a switch that cuts the power at any moment. The database
// is the real one. The disk is simulated in memory, and slow enough that one
// can watch it.
package playground

import (
	"errors"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/retgere5/emberdb"
	"github.com/retgere5/emberdb/internal/crashfs"
	"github.com/retgere5/emberdb/pkg/db"
	"github.com/retgere5/emberdb/pkg/sql"
)

const (
	fileName       = "bank.db"
	pageSize       = 1024
	checkpointSize = 16 << 10
	cacheSize      = 64 << 10
	firstTransfers = 200 // made before anybody watches
)

// Disk times: an operation of a real disk takes far less than the blink of an
// eye, one of a disk in slow motion long enough to follow.
var (
	atOnce     = func(crashfs.Op) time.Duration { return 0 }
	slowMotion = func(op crashfs.Op) time.Duration {
		switch op.Kind {
		case crashfs.OpWrite:
			return 140*time.Millisecond + time.Duration(op.Len/pageSize)*90*time.Millisecond
		case crashfs.OpSync:
			return 340 * time.Millisecond
		}
		return 140 * time.Millisecond
	}
)

// powerError is why a machine that is not running gives no answer.
type powerError string

func (e powerError) Error() string { return string(e) }

const (
	errOff      = powerError("there is no power")
	errStarting = powerError("the database is still recovering")
	errNoPower  = powerError("the power went out before the answer came")
	errRunning  = powerError("the machine is already on")
)

var (
	errNotOpen = errors.New("the database is not open")
	errNoMoney = errors.New("the bank needs two accounts, and one of them needs money")
)

// Power says whether the machine is running.
type Power int

// The states of a machine.
const (
	Off      Power = iota
	Starting       // the database is recovering
	On
	failing // the power is out, but not every goroutine knows yet
)

// phase is what the database is using the disk for.
type phase int

const (
	idle     phase = iota
	logging        // a commit is written to the log
	copying        // pages from the log are copied into the database file
	emptying       // the log starts over
)

// Machine is a computer with an emberdb database on its disk. All methods can
// be called from any goroutine.
type Machine struct {
	pace   func(crashfs.Op) time.Duration
	watch  func()
	blind  bool // nobody asks for the state, so a cut need not be examined
	noSync bool // for a test: a database that does not wait for the disk

	turn sync.Mutex // held by whoever changes the database, until the answer

	mu    sync.Mutex // guards the fields below; not held while the database works
	rng   *rand.Rand
	power Power
	busy  int        // calls that are using the database
	quiet *sync.Cond // signalled when busy is zero, and when a cut is settled
	disk  *disk
	d     *emberdb.DB

	// The ledger: what the database holds after everything that was
	// confirmed, and what it would hold if the change under way counted too.
	// After a power cut it must hold one or the other.
	confirmed string
	next      string
	running   *change

	transfers int        // confirmed so far
	yours     int        // confirmed changes from the console
	surprises int        // changes found after a cut although they were not confirmed
	latest    []Transfer // the last transfers confirmed
	stuck     error      // why the bank cannot make a transfer

	op      crashfs.Op // the last operation, and what it was for
	phase   phase
	steps   int // operations so far
	takes   time.Duration
	cuts    int
	hit     hit
	scars   map[place]scar
	verdict string
	broken  bool
}

// Transfer is one the bank made.
type Transfer struct {
	ID     int64
	Payer  string
	Payee  string
	Amount int64
}

// change is what one transaction does: a transfer of the bank, or something
// from the console.
type change struct {
	transfer *Transfer
}

func (c change) String() string {
	if c.transfer == nil {
		return "your change"
	}
	return "transfer " + strconv.FormatInt(c.transfer.ID, 10)
}

var names = []string{"Ana", "Bo", "Cem", "Dee", "Eli", "Fay", "Gus", "Hana", "Ivy", "Jon"}

// New returns a machine that is on, with a bank that has made its first
// transfers. From now on its disk works in slow motion, and watch is called
// whenever State may have changed. watch must return quickly.
func New(seed int64, watch func()) (*Machine, error) {
	m, err := build(seed, firstTransfers)
	if err != nil {
		return nil, err
	}
	m.pace, m.watch = slowMotion, watch
	return m, nil
}

// build returns a machine with a disk that takes no time.
func build(seed int64, transfers int) (*Machine, error) {
	m := &Machine{pace: atOnce, watch: func() {}}
	m.quiet = sync.NewCond(&m.mu)
	m.seed(seed)
	m.disk = newDisk(crashfs.New(), m.step, m.changed)
	d, err := emberdb.OpenWith(fileName, m.options())
	if err != nil {
		return nil, err
	}
	m.d, m.power = d, On
	c := d.Conn()
	defer c.Close()
	if err := c.ExecScript("BEGIN;" +
		"CREATE TABLE accounts (id INTEGER PRIMARY KEY, name TEXT NOT NULL, balance INTEGER NOT NULL);" +
		"CREATE TABLE transfers (id INTEGER PRIMARY KEY, payer TEXT NOT NULL, payee TEXT NOT NULL, amount INTEGER NOT NULL);" +
		"INSERT INTO accounts (name, balance) VALUES ('" + strings.Join(names, "', 1000), ('") + "', 1000)"); err != nil {
		return nil, err
	}
	// The first transfers share one transaction, which is quicker.
	for i := 0; i < transfers; i++ {
		t, err := m.move(c)
		if err != nil {
			return nil, err
		}
		m.settle(change{transfer: t}, "")
	}
	if m.confirmed, err = dump(c); err != nil {
		return nil, err
	}
	_, err = c.Exec("COMMIT")
	return m, err
}

func (m *Machine) seed(seed int64) { m.rng = rand.New(rand.NewSource(seed)) }

func (m *Machine) options() *db.Options {
	return &db.Options{
		FS: m.disk, PageSize: pageSize, CheckpointSize: checkpointSize, CacheSize: cacheSize, NoSync: m.noSync,
	}
}

func (m *Machine) changed() { m.watch() }

// step is called by the disk as an operation starts. It notes what the
// operation is for and says how long it takes.
func (m *Machine) step(op crashfs.Op) time.Duration {
	m.mu.Lock()
	m.op, m.phase = op, phaseOf(op, m.phase)
	m.steps++
	m.mu.Unlock()
	takes := m.pace(op)
	m.mu.Lock()
	m.takes = takes
	m.mu.Unlock()
	return takes
}

// phaseOf tells what an operation is for from the file it touches. A sync of
// the log belongs to what was written there before it.
func phaseOf(op crashfs.Op, before phase) phase {
	switch {
	case op.Kind == crashfs.OpSyncDir:
		return idle
	case op.Name == fileName:
		return copying
	case op.Kind == crashfs.OpSync:
		return before
	case op.Kind == crashfs.OpTruncate || op.Off == 0:
		return emptying
	default:
		return logging
	}
}

// enter returns the database for a call that uses it. The call must end with
// leave.
func (m *Machine) enter() (*emberdb.DB, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.power == Starting:
		return nil, errStarting
	case m.power != On:
		return nil, errOff
	case m.d == nil:
		return nil, errNotOpen
	}
	m.busy++
	return m.d, nil
}

func (m *Machine) leave() {
	m.mu.Lock()
	if m.busy--; m.busy == 0 {
		m.quiet.Broadcast()
	}
	m.mu.Unlock()
	m.changed()
}

// blame returns the error a call ends with. Whatever fails after the power
// went out fails for that reason.
func (m *Machine) blame(err error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil && m.power != On {
		return errNoPower
	}
	return err
}

// transfer moves some money from one account to another, in one transaction.
func (m *Machine) transfer() error {
	d, err := m.enter()
	if err != nil {
		return err
	}
	defer m.leave()
	m.turn.Lock()
	defer m.turn.Unlock()
	c := d.Conn()
	defer c.Close()
	if _, err := c.Exec("BEGIN"); err != nil {
		return m.blame(err)
	}
	t, err := m.move(c)
	if err != nil {
		return m.blame(err)
	}
	return m.commit(c, change{transfer: t})
}

// move makes a transfer in the open transaction of c.
func (m *Machine) move(c *emberdb.Conn) (*Transfer, error) {
	res, err := c.Exec("SELECT name, balance FROM accounts WHERE name IS NOT NULL AND balance IS NOT NULL")
	if err != nil {
		return nil, err
	}
	t, ok := m.choose(res.Rows)
	if !ok {
		return nil, errNoMoney
	}
	for _, st := range []struct {
		text string
		args []interface{}
	}{
		{"UPDATE accounts SET balance = balance - ? WHERE name = ?", []interface{}{t.Amount, t.Payer}},
		{"UPDATE accounts SET balance = balance + ? WHERE name = ?", []interface{}{t.Amount, t.Payee}},
		{"INSERT INTO transfers (payer, payee, amount) VALUES (?, ?, ?)", []interface{}{t.Payer, t.Payee, t.Amount}},
	} {
		if _, err := c.Exec(st.text, st.args...); err != nil {
			return nil, err
		}
	}
	if res, err = c.Exec("SELECT max(id) FROM transfers"); err != nil {
		return nil, err
	}
	t.ID, _ = res.Rows[0][0].(int64)
	return &t, nil
}

// choose picks who pays whom how much. The payer can afford it.
func (m *Machine) choose(accounts [][]interface{}) (Transfer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, i := range m.rng.Perm(len(accounts)) {
		payer, _ := accounts[i][0].(string)
		balance, _ := accounts[i][1].(int64)
		if balance < 1 {
			continue
		}
		most := int64(90)
		if balance < most {
			most = balance
		}
		for _, j := range m.rng.Perm(len(accounts)) {
			if payee, _ := accounts[j][0].(string); payee != payer {
				return Transfer{Payer: payer, Payee: payee, Amount: 1 + m.rng.Int63n(most)}, true
			}
		}
	}
	return Transfer{}, false
}

// commit ends the transaction on c. Before that it notes what the database
// will hold then: if the power goes out before the answer, that is one of the
// two states it may be found in. A commit the power cut overtook does not
// count as confirmed, even if the database had finished it: nobody was left
// to hear about it.
func (m *Machine) commit(c *emberdb.Conn, what change) error {
	next, err := dump(c)
	if err != nil {
		return m.blame(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.power != On {
		return errNoPower // the one the power cut hit stays in the ledger
	}
	m.next, m.running = next, &what
	m.mu.Unlock()
	_, err = c.Exec("COMMIT")
	m.mu.Lock()
	if m.power != On {
		return errNoPower
	}
	m.running = nil
	if err != nil {
		return err
	}
	m.settle(what, next)
	return nil
}

// settle enters a change in the ledger.
func (m *Machine) settle(what change, state string) {
	m.confirmed, m.next, m.running = state, "", nil
	if what.transfer == nil {
		m.yours++
		return
	}
	m.transfers++
	m.stuck = nil
	m.latest = append(m.latest, *what.transfer)
	if n := len(m.latest) - shownTransfers; n > 0 {
		m.latest = append([]Transfer(nil), m.latest[n:]...)
	}
}

// powerOff is the moment the power goes out.
func (m *Machine) powerOff() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.power == On || m.power == Starting {
		m.hit = hit{starting: m.power == Starting, change: m.running}
		if m.hit.starting || m.hit.change != nil {
			m.hit.phase, m.hit.sync = m.phase, m.op.Kind == crashfs.OpSync
		}
		m.power = failing
		m.disk.powerOff()
	}
}

// Cut cuts the power. When it returns, nothing runs any more and what is left
// on the disk is settled.
func (m *Machine) Cut() {
	m.powerOff()
	m.mu.Lock()
	for m.power == failing && m.busy > 0 {
		m.quiet.Wait()
	}
	if m.power == failing {
		m.power = Off
		m.quiet.Broadcast()
		m.cuts++
		m.verdict, m.broken = "", false
		old := m.disk
		m.disk = newDisk(old.left(m.rng.Int63()), m.step, m.changed)
		if !m.blind {
			m.examine(old, m.disk)
		}
	}
	m.mu.Unlock()
	m.changed()
}

// Start turns the power back on: the database recovers, and what it holds
// then is compared with the ledger.
func (m *Machine) Start() error {
	m.mu.Lock()
	if m.power != Off {
		m.mu.Unlock()
		return errRunning
	}
	m.power = Starting
	m.busy++
	defer m.leave()
	opts := m.options()
	m.mu.Unlock()
	m.changed()

	d, err := emberdb.OpenWith(fileName, opts)
	var found string
	if err == nil {
		found, err = dump(d)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.power != Starting {
		return errNoPower
	}
	m.d, m.power = d, On
	m.judge(found, err)
	return err
}

// judge compares what the database holds with the ledger.
func (m *Machine) judge(found string, err error) {
	running := m.running
	v := verdict{transfers: m.transfers, yours: m.yours, total: m.total(), running: running, hit: m.hit}
	switch {
	case err != nil:
		m.broken, m.verdict = true, "The database does not open any more: "+err.Error()+". "+reportBug
	case found == m.confirmed:
		m.verdict = v.String()
		m.next, m.running = "", nil
	case running != nil && found == m.next:
		v.kept = true
		m.verdict = v.String()
		m.surprises++
		m.settle(*running, found)
	default:
		m.broken, m.verdict = true, "The database does not hold what was confirmed before the cut. "+reportBug
		m.confirmed, m.next, m.running = found, "", nil
	}
}

// total returns what the accounts add up to, or nothing if there is no such
// table any more.
func (m *Machine) total() string {
	if m.d == nil {
		return ""
	}
	res, err := m.d.Exec("SELECT sum(balance) FROM accounts")
	if err != nil {
		return ""
	}
	n, ok := res.Rows[0][0].(int64)
	if !ok {
		return ""
	}
	return comma(n)
}

// Work lets the bank make transfers, with a rest before each, until the power
// goes out.
func (m *Machine) Work(rest time.Duration) {
	m.mu.Lock()
	off := m.disk.off
	m.mu.Unlock()
	for {
		timer := time.NewTimer(rest)
		select {
		case <-timer.C:
		case <-off:
			timer.Stop()
			return
		}
		err := m.transfer()
		if _, ok := err.(powerError); ok {
			return
		}
		if err != nil {
			m.mu.Lock()
			m.stuck = err
			m.mu.Unlock()
			m.changed()
		}
	}
}

// session is what a DB and a Conn have in common.
type session interface {
	Exec(query string, args ...interface{}) (*emberdb.Result, error)
	Tables() ([]string, error)
	Schema(name string) (string, error)
}

// dump writes down everything a session can see: the definition of every
// table and all of its rows.
func dump(s session) (string, error) {
	tables, err := s.Tables()
	if err != nil {
		return "", err
	}
	var b []byte
	for _, name := range tables {
		schema, err := s.Schema(name)
		if err != nil {
			return "", err
		}
		b = append(append(b, schema...), '\n')
		res, err := s.Exec("SELECT * FROM " + sql.QuoteIdent(name))
		if err != nil {
			return "", err
		}
		for _, row := range res.Rows {
			for _, v := range row {
				switch v := v.(type) {
				case int64:
					b = strconv.AppendInt(b, v, 10)
				case string:
					b = strconv.AppendQuote(b, v)
				default:
					b = append(b, "NULL"...)
				}
				b = append(b, ' ')
			}
			b = append(b, '\n')
		}
	}
	return string(b), nil
}
