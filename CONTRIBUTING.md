# Contributing to emberdb

Thanks for taking the time. emberdb is meant to be read as much as run, so a
good change is one that keeps the code easy to follow.

## Getting started

You need Go 1.21 or newer and nothing else.

    git clone https://github.com/retgere5/emberdb
    cd emberdb
    go test ./...

On Linux and macOS, run the tests with the race detector too:

    go test ./... -race

`go test ./... -short` runs a lighter version of the crash tests, which is
handy while you work.

`go run ./cmd/playground` builds the [playground](https://retgere5.github.io/emberdb/)
and shows it on http://localhost:8080. Use a recent Go for it, 1.24 or newer: in
old versions, goroutines in a browser can get stuck. The page itself is in
`cmd/playground/web`, and what happens behind it in `internal/playground`. The
test of the program it runs needs Node:

    GOOS=js GOARCH=wasm go test ./cmd/playground -exec "$(go env GOROOT)/lib/wasm/go_js_wasm_exec"

## What a change needs

- A test that fails without the change and passes with it. For a bug, the
  test should reproduce the bug.
- `gofmt` and `go vet ./...` clean, and `go test ./...` green.
- If it touches the pager, the B+tree, the log or recovery, the crash tests in
  `pkg/db` must stay green. They are the project's main safety net.
- If it reads bytes from a file, or parses SQL, let the fuzz test for that code
  run for a minute: `FuzzParse` in `pkg/sql`, `FuzzDeserialize` in `pkg/btree`,
  `FuzzCommitted` in `pkg/wal`, `FuzzDamagedFile` in `pkg/db`, and
  `FuzzDamagedEntries` for schemas and rows. For example:

      go test ./pkg/db -run '^$' -fuzz FuzzDamagedFile -fuzztime 1m

- No dependencies outside the standard library.
- Plain ASCII in code, comments and docs.
- One change per pull request, with a commit message that says what changed
  and why.

## Where to start

Issues labelled "good first issue" are small and self-contained. If you want
to work on something bigger, please open an issue first, so we can agree on
the approach before you write the code.

## Reporting a bug

Include the commit or version, your OS and Go version, and what you did. A
failing test is the best bug report there is.

## Scope

Some things are left out on purpose; see "Deliberately out of scope" in the
README. If you think one of them should come in, an issue is the place to make
the case.
