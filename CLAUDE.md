# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

Borg lets one person work through many coding-agent sessions at once. The code, the messages and the docs use these words throughout:

- **Queen**: the user. **Drone**: one agent session in a Rex terminal. A drone's session is its **body**; a hand over gives a directive a fresh one.
- **Cube**: one independent set of directives, areas and drones. Its **home** is the directory with its records.
- **Vinculum**: the daemon of one cube.
- **Directive**: a piece of work given to a drone. **Area**: a part of the work that drones address by name, with projects, rules and entries that drones learned.
- **Harness**: the agent program, one of `claude`, `codex`, `pi`, `agy`. **Subscription**: one account with one harness.

`VISION.md` says what borg is for. `PLAN.md` is the design and the reference: every command, every file format, the stages, and under "Open" what does not work yet. `README.md` is the user guide. `PLAN.md` and `README.md` describe what the code does now and are kept in step with it.

## Commands

```sh
make build                 # bin/borg
make install               # go install ./cmd/borg
make test                  # go vet, go test -race ./..., byte-compile lisp/borg.el with warnings as errors, ERT tests
gofmt -l .                 # prints nothing when the code is formatted
go test ./internal/vinculum/ -run 'TestADroneIsPickedByItsSize' -count=1   # one Go test
make reach                 # drones on a second Rex server
make delivery ROUNDS=10    # mail delivery in real Rex terminals
go vet -tags rex ./test/...
```

- The tests of `internal/vinculum` take about two minutes under `-race`.
- `make reach` and `make delivery` are behind the build tag `rex`. They need `rex` and a running Rex server, start drones with the stand-in harness in `test/fakeharness`, and spend no tokens.
- The Emacs steps of `make test` load compat, cond-let, llama, transient, with-editor, magit, alert and markdown-ts-appear from `$(ELISP)`, which is `~/.emacs.d/lib` unless `make test ELISP=DIR` names another. The ERT step takes the tree-sitter grammars `markdown` and `markdown-inline` from `$(GRAMMARS)`, which is `~/.emacs.d/var/tree-sitter-grammars/darwin` unless set, and skips the tests of Markdown in the inbox and in the words of a directive without them, and those of what markdown-ts-appear draws without that package. One ERT test:

  ```sh
  L=~/.emacs.d/lib
  emacs -Q --batch -L $L/compat -L $L/cond-let -L $L/llama -L $L/transient/lisp -L $L/with-editor/lisp \
    -L $L/magit/lisp -L $L/alert -L $L/markdown-ts-appear \
    -L lisp -L test -l borg-test --eval '(ert-run-tests-batch-and-exit "borg-test-the-inbox-lists-what-waits")'
  ```

### Trying the binary by hand

- Set `BORG_CONFIG_DIR` and `XDG_DATA_HOME` to scratch directories. Without them a command reads and writes the Queen's own `~/.config/borg` and `~/.local/share/borg`.
- Inside a Rex terminal `REX_BLOCK` is set, and a Queen's command then opens drone terminals as tabs in that session. Run it with `env -u REX_BLOCK`. Without it a cube's drones run in a Rex session named `borg-CUBE`.
- `borg new`, `borg area add` and `borg cube init` without `--no-guide` start a real harness session on the Queen's account. The first command for a cube starts its vinculum, which `borg vinculum stop --cube NAME` ends.

## Architecture

One Go binary, `borg` in `cmd/borg`, is the daemon and every client of it.

- `borg vinculum` runs a cube's daemon, `internal/vinculum`. It serves HTTP with JSON on the Unix socket `vinculum.sock` in the cube's home. `internal/api` holds the types both sides use.
- Every other subcommand is a client. `connect` in `cmd/borg/client.go` finds the cube and starts its vinculum when none answers.
- The environment says who calls. With `BORG_SOCKET` set, the process is in a drone's terminal: it reaches only that cube, and `REX_BLOCK`, the ID of its Rex terminal, says which drone it is. Otherwise it is the Queen, and the cube is the one `--cube` names, else the default in `cubes.toml`. Most commands are either the Queen's or a drone's (`cmd/borg/queen.go`, `cmd/borg/drone.go`).
- A drone is a harness session that the vinculum starts in a Rex terminal. The harness's hooks call `borg hook`, and through them the vinculum tells a new body what borg is, attaches waiting mail to a prompt or to the end of a turn, and refuses tool calls. An idle drone is woken by a line typed into its terminal through Rex. PLAN.md describes this under "Hooks" and "Delivery".
- `lisp/borg.el` is the Emacs client. It runs the `borg` program with `--json` and reads `borg watch` for changes; it does not talk to the socket.

Boundaries that the packages keep:

- Only the vinculum touches a cube's home. `internal/home` reads and writes its files (`cube.toml`, `area.md`, `directive.md`, `record.md`) and commits the home to git after each change. `internal/store` is `state.db`, SQLite; a schema change is one more entry at the end of `migrations` in `internal/store/store.go`.
- Nothing outside `internal/harness` is specific to a harness. An adapter there gives the start line, the hook protocol, the variable that names the config directory and the command that says whether the harness is signed in.
- Every call to the `rex` binary is in `internal/rex`.
- Every request to a model's API is in `internal/namer`, which asks a model for the name of a directive.
- `internal/machine` is what the vinculum does on a machine, this one or another: programs, files, and the far end of a link that `borg link` runs there.
- `internal/policy` holds grants and the list of tool calls that are refused; `internal/githook` holds the git hooks that run for a drone.

Where the main decisions are made in `internal/vinculum`: `runs.go` picks the subscription, model and effort a body runs on; `request.go` is a drone handing work to an area; `drones.go` starts and hands over bodies; `mail.go` is delivery; `act.go` and `inbox.go` are the steps a drone asks for and the Queen's inbox; `link.go` is drones on other machines.

The Queen's config directory, `$BORG_CONFIG_DIR`, else `$XDG_CONFIG_HOME/borg`, else `~/.config/borg`, holds `cubes.toml` (`internal/cubes`) and a `subscriptions.toml` that defines the subscriptions and says what a cube's `cube.toml` leaves open; a cube's `cube.toml` names those it uses with `use`. Its `workflows` directory holds the workflows, which say how the drone of a directive works with the Queen; `internal/home` reads them.

## Tests

- Tests of `internal/vinculum` run the daemon in the test against a fake Rex and real git repositories; `newCube` in `vinculum_test.go` sets one up.
- Tests in `cmd/borg` build the binary and run it against a `rex` shell script; `newWorld` in `lifecycle_test.go` sets that up. It names `commands` so that the commands are linked into the test binary: without that, Go's test cache answers for a command that changed.
- Drones in tests run the harness `fake`, the program in `test/fakeharness`, which the vinculum takes from `BORG_FAKE_HARNESS`. Where a test needs `claude`, `codex`, `pi` or `agy` on `PATH`, it puts a shell script of that name on a `PATH` of its own.
- No test reads the Queen's own config directory: the ones that run commands set `BORG_CONFIG_DIR`.
- `test/borg-test.el` runs `borg.el` against a shell script that stands in for the `borg` program.
- Test names are sentences about the behaviour, such as `TestADroneIsPickedByItsSize`, and what a command prints or refuses with is a plain sentence, whose wording the tests assert on.
