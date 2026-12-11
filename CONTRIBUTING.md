# Contributing to Disk Space Cowboy

Thanks for riding along. Bug reports, detector ideas and pull requests are all welcome.

## Ground rules

- **Safety first.** Anything that changes the disk must go through a `plan.Plan`,
  be validated by the `plan.Guard`, and be approved by a human. There is no `--yes`
  flag, and there won't be one. Model output is never executed as a command.
- **Deterministic by default.** Core commands must work offline, with no AI.
- **Privacy.** Never send file contents to a model. New tool output must flow
  through the agent's `Redactor`.
- **No personal data in the repo.** Use generic paths (`/home/user`, `C:\Users\user`)
  in tests, docs and examples.

## Development

Requires Go (see `go.mod` for the version).

```sh
go build ./...
go vet ./...
go test ./...
go run ./cmd/dscowboy --help
```

To keep your real state untouched while testing, point dscowboy at a scratch folder:

```sh
export DSCOWBOY_CONFIG=/tmp/dsc/config.yaml
export DSCOWBOY_STATE_DIR=/tmp/dsc/state
export DSCOWBOY_CACHE_DIR=/tmp/dsc/cache
```

`DSCOWBOY_TEST_REAL_TRASH=1 go test ./internal/trash/` round-trips a file through
your real OS trash.

## Adding a junk detector

Detectors live in `internal/junk`. A good detector:

1. Points at data that is **regenerable** (caches, build output) or clearly
   abandoned, and says so in its `Note`.
2. Prefers the tool's own cleanup command (`npm cache clean`, `docker system prune`)
   when one exists, via a fixed argv.
3. Marks anything a person might miss as `review` instead of `safe`.
4. Uses `Advice` (not an action) for locations that need admin rights.
5. Comes with a test.

## Pull requests

- Keep changes focused; include tests.
- Run `gofmt`, `go vet` and `go test ./...` before pushing.
- Describe what you tested and on which OS.

## Dependencies

Dependency updates are made manually and reviewed; there is no automated
update bot.
