# emberdb, part 6: input you did not write

So far every part assumed that whoever talks to the database means well. This
one is about input from people who might not: a name typed into a login form,
a second request sent at just the right moment, a database file from who knows
where. The SQL layer, the transactions and the storage each have something to
lose to one of them.

emberdb is a good place to look at this from, because its parser can print
what it read. Most explanations of SQL injection show an attack string and the
damage it does. The step in between, what the string does to the statement, is
where the whole problem sits, and it takes one line of output to see it.

`cmd/injectdemo` runs the examples below, and the tests are in
`security_test.go` and in the two files called `damage_test.go`.

## What the parser sees

Here is a login that pastes what it is given into a statement:

```go
q := "SELECT id, name FROM users WHERE name = '" + name + "' AND pin = " + pin
```

For the name `ada` and the PIN 0, the parser reads the following. The
parentheses show the tree, as in [part 3](03-sql.md):

```
SELECT id, name FROM users WHERE ((name = 'ada') AND (pin = 0))
```

Two conditions joined by AND, which is what the author had in mind. Now
someone types `ada' OR 'x' = 'x` as the name:

```
SELECT id, name FROM users WHERE ((name = 'ada') OR (('x' = 'x') AND (pin = 0)))
```

The quote in the name closed the string early, and the rest of the name became
SQL. AND binds more tightly than OR, so the PIN now belongs to a condition that
nobody needs, and being called ada is enough to get in. The name `ada' --` gets
there with less typing, because it turns the rest of the statement into a
comment:

```
SELECT id, name FROM users WHERE (name = 'ada')
```

Nothing went wrong in the parser. It was given a statement and read it
correctly. Which characters came from the programmer and which from a stranger
was lost before it ran, when the strings were joined. That is why a database
cannot fix this from its side. It is also why looking for suspicious
characters does not work: O'Brien has a quote in the name for good reasons, and
pasted into the statement above it is a syntax error.

To see both readings of any name you like:

    go run ./cmd/injectdemo "ada' OR 'x' = 'x"

## A login that answers questions

The famous attack is `'; DROP TABLE users; --`. Here it does nothing, because
`Exec` runs a single statement and takes anything after the semicolon as an
error. That stops the crudest attack and none of the others.

The statement does not even have to print what the attacker is after. This
name turns the login into a question:

    x' OR name = 'ada' AND pin > 5000 OR 'a' = 'b

If it lets you in, ada's PIN is above 5000, and if not, it is not. Each answer
halves what is left, so fourteen logins are enough for any PIN of four digits.
With LIKE the same works for text, one letter at a time. UNION and subqueries,
which emberdb does not have, make this faster, but a yes or a no is all it
takes.

## A value that never meets the lexer

The way out is old and simple:

```go
d.Exec("SELECT id, name FROM users WHERE name = ? AND pin = ?", name, pin)
```

People often explain this by saying that the database escapes the values.
There is no escaping anywhere in emberdb. The `?` is a token of its own, and
the parser turns it into a node that holds nothing but a number:

```go
case t.Kind == TokParam:
	p.next()
	p.params++
	return &Param{Index: p.params}, 0, nil
```

By the time `Exec` looks at the values, the statement is already a tree:

```
SELECT id, name FROM users WHERE ((name = ?) AND (pin = ?))
```

When the evaluator comes to that node, it takes the value out of a list:

```go
case *sql.Param:
	...
	return en.params[e.Index-1], nil
```

The name goes from the caller straight to the comparison. It never passes
through the lexer, so there is no moment at which a quote in it could mean
anything. A test stores ten strings like the ones above as the names of users,
finds every one of them again by name, and gets in with none.

There are three things a parameter does not do, and each of them surprises
people:

- It stands for a value, never for a name. `SELECT name FROM ?` is at least an
  error. `ORDER BY ?` runs, and sorts by the constant it was given, which is
  not sorting at all. If users may choose the column, let them choose from a
  list that the program holds, and put the entry from the list into the
  statement.
- In a pattern, its wildcards count. `name LIKE ?` with the value `%` matches
  everybody. The tree is the same, so this is no injection, but a search box
  built like that can be asked for everything.
- It keeps its type. `pin = ?` with the text `"0"` fails with
  `cannot compare INTEGER with TEXT`. MySQL would compare the two as numbers,
  and there `'abc' = 0` is true, which has let people past checks like this
  one.

## Two requests at once

An attacker also decides when requests arrive. Here is a withdrawal, with its
errors left out:

```go
r, _ := d.Exec("SELECT id FROM accounts WHERE id = 1 AND balance >= 100")
if len(r.Rows) == 1 {
	d.Exec("UPDATE accounts SET balance = balance - 100 WHERE id = 1")
	payOut(100)
}
```

Both statements are fine, and so is every value in them. But send the request
twice at the same moment, and both can pass the check before either takes the
money. The balance ends up at -100, and 200 have been paid out. In 2017 the
[ACIDRain paper](https://doi.org/10.1145/3035918.3064037) looked for this kind
of hole in twelve popular shop systems and found 22 critical attacks, among
them ways to spend a gift card more than once.

The obvious answer is a transaction around the two statements, and in many
databases it is not enough. PostgreSQL, for one, runs transactions at
[read committed](https://www.postgresql.org/docs/current/transaction-iso.html)
unless told otherwise. There the second request waits for the first one to
commit and then takes the money too. Its check was a separate statement, and
nothing makes it run again.

In emberdb there is only one isolation level, the strongest, and
[part 5](05-concurrency.md) showed how it comes about: a transaction may write
only if nobody has committed since it began. Run the check and the update on a
`Conn`, between BEGIN and COMMIT, and the second request fails with
`ErrConflict`. It rolls back, starts over, and this time the check says no.

One statement can also do both, without a transaction:

```sql
UPDATE accounts SET balance = balance - 100 WHERE id = 1 AND balance >= 100
```

If `RowsAffected` is 0, there was not enough money. A test runs all three
versions.

## The file is input too

All of this arrives through the API. A database file can come from anywhere:
an upload, an attachment, a backup that has been through other hands. Up to
this part, emberdb believed every byte of its file.

To find out what that was worth, I wrote a fuzz test that takes a good
database, changes a few bytes of it, opens it and uses it. It found a scan
that never ended, and after each fix it took less than a second to come up
with the next problem, two different panics. Going through the code with that
in mind turned up more. All in all:

- Three changed bytes made a leaf link to itself, and a scan went around it
  forever. An internal page that points to itself was worse. An insert followed
  it by calling itself, until the stack was full, and Go cannot recover from
  that: the whole program is gone, whatever else it was doing.
- The leaf chain could lead to a page that is not a leaf, and a delete could
  try to merge a leaf with an internal page. Both ended in a panic.
- Recovery puts a page of the log where its number says. A page number in the
  billions would have made the database file terabytes long.
- The header of the log says how large its pages are, and the reader set aside
  that much memory before it looked at anything else, up to 4 GB. The checksum
  in the header was no help. It is a CRC, which finds accidents, and anyone can
  compute one.

Most of the fixes are bounds. A tree gains a level only when its root
overflows, so no real tree has more than 64 of them, and a path that goes on
for longer is an error. Page sizes have a limit. A log may only add pages one
after another, since that is all a transaction ever does.

The circle of leaves took a little more thought. A scan cannot keep a list of
every leaf it has seen, because for a large table that is a lot of memory for
something that never happens. It does not have to. It remembers a single leaf,
and moves on to a later one after 1 step, then after 2, 4, 8 and so on. Once it
is going around in a circle, it is only a matter of time until it remembers a
leaf for longer than one round takes, and then it comes back to it:

```go
if n.nextLeaf == mark {
	return fmt.Errorf("the leaves after page %d lead back to it", mark)
}
id = n.nextLeaf
if steps++; steps == limit {
	mark, steps, limit = id, 0, 2*limit
}
```

This is Brent's algorithm. It costs one comparison per leaf.

The fuzz test has since run close to two million damaged files without a
panic. A second one damages schemas, rows and index entries, and runs a list
of statements over them.

An error instead of a crash is all that this promises. It does not promise to
notice every change. The log has checksums, because a power loss can tear it,
but the pages of the database file have none. One changed letter in a text is a
different text, and not even `Check` will object. A checksum would catch it if
it was an accident, and not if it was a person, who can compute a new one. If
it matters who wrote a file, keep it where nobody else can write.

## What stays in the file

The file is not encrypted. Whoever can read it can read the data, so its
permissions are its access control. A new file gets the usual ones, which on
most Unix systems means that every user of the machine can read it. If they
should not, keep the database in a directory they cannot enter.

Then there is the data you thought was gone. Many databases, SQLite among them
unless told otherwise, mark the space of a deleted row as free and leave its
bytes there until something else needs the room. emberdb writes a page as a
whole, from a buffer that starts out as zeros, and a page on the free list
holds nothing but a marker and a link to the next. So a deleted row is gone
from the file after the next checkpoint. A test deletes rows and searches the
file for them.

There is an exception, and it is keys. When a leaf splits, the first key of its
right half is copied into the page above as a separator, and deleting the row
does not touch that copy. I put an index on a column, deleted 200 of its values
and searched the file: two were still there. A value that was a primary key or
had an index can outlive its row.

## What nothing here protects from

- There are no users and no permissions inside the database. Whoever can open
  it can do everything. Deciding who may ask for what is the program's job.
- There are no limits on what a statement may cost. The parser refuses
  expressions that are nested too deeply, and LIKE cannot be made to take
  exponential time, but nothing stops a query that sorts the largest table in
  memory. If strangers may write whole statements, run them in a process that
  you can kill.

## The end of the plan

This was the last of the six parts I set out to write. What began as a file
with pages in it now runs SQL, survives a power loss at any moment, lets
readers and a writer work side by side, and does not fall over when someone
hands it a broken file. It is still small enough to read in a weekend, and
that was the point.

There is plenty it does not do, and the
[open issues](https://github.com/retgere5/emberdb/issues) are a good place to
start if you want to change that.
