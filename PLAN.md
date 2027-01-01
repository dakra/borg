# Borg: build plan

Status: stages 0 to 7 are done. What stands under "Later" is not built.
[VISION.md](VISION.md) says what borg is. This file says how it is built and in what order.

## Stack

| Part | Choice |
|---|---|
| Program | One Go binary, `borg`. `borg vinculum` runs the daemon; every other subcommand is a client of it |
| Client to vinculum | HTTP with JSON over a Unix socket, plus one stream of changes. The vinculum listens on no network port |
| State that moves | SQLite, one file per cube |
| The record | Plain files in one git repository per cube |
| Files the Queen edits | TOML, including the header of entry and directive files |
| Terminals | Rex, through the `rex` binary: its subcommands where they exist, `rex api call` otherwise |
| Other machines | The Rex server of each: `rex -S` for its tabs, `rex cp` for the binary, `rex forward` for the socket |
| Repositories | The `git` binary |
| A drone's access to borg | The `borg` binary through the harness's shell tool. No MCP server |
| Emacs client | `borg.el`: asynchronous `borg … --json` processes and one `borg watch --json` for each cube; magit-section, transient and alert |
| Harnesses | Claude Code, Antigravity CLI (`agy`), pi, Codex |

All contact with Rex sits in one package, because Rex is a preview release.
SQLite comes through `modernc.org/sqlite`, which needs no C compiler, and TOML through `github.com/BurntSushi/toml`.

### Source layout

```
cmd/borg/             the binary: the client subcommands and `borg vinculum`
internal/vinculum/    the daemon: socket, routing, delivery, budgets, actions
internal/api/         what the client and the vinculum say to each other
internal/cubes/       the Queen's list of cubes
internal/store/       SQLite
internal/home/        a cube's files and their git commits
internal/rex/         every call to the `rex` binary
internal/machine/     what the vinculum does on a machine: programs, files, and the far end of a link
internal/harness/     one adapter per harness
internal/namer/       every request to a model's API: the name of a directive
internal/policy/      grants, the refuse list, marking
internal/githook/     the git hooks that run for a drone
lisp/borg.el          the Emacs client
test/borg-test.el     the ERT tests of borg.el
test/fakeharness/     a stand-in harness for tests
test/delivery/        mail delivery in real Rex terminals, with the stand-in harness
test/reach/           drones on a second Rex server, with the stand-in harness
```

## Cubes

A cube is one independent Collective: a home directory with its own vinculum process, socket, git repository, database and subscription list.
Nothing is shared between cubes.

- A drone belongs to the cube that started it and reaches only that cube's socket.
- Each subscription names its harness and that harness's config directory. The Queen defines her subscriptions once, and a cube names those it spends.
- A cube's vinculum starts with the first `borg` command for that cube. On start it compares its list of drones with the Rex tabs that are alive.
- The vinculum runs on the machine the Queen sits at. A `borg` call waits and retries while the vinculum cannot be reached.
- The Queen's commands name a cube or use the default one. Her config directory, `~/.config/borg` unless `BORG_CONFIG_DIR` or `XDG_CONFIG_HOME` says otherwise, holds `cubes.toml`, which lists the cubes, their homes and the default one, and can hold a `subscriptions.toml` that defines her subscriptions and says what a cube's `cube.toml` leaves open.
- A cube can have a directory of its own, `dir` in `cube.toml`, set with `borg cube set-dir`, which changes only that line of the file. A directive that names no other place starts there, so she can talk to the cube from anywhere.
- `borg setup` looks at what the machine has for drones: `rex` and an answer from its server, `git`, and each harness, by its name on `PATH` and by the harness's own command that says whether it is signed in.
  - Where her config directory has no `subscriptions.toml`, it writes one, which she alone can read: the file can hold the keys of APIs. On a terminal it asks for the harnesses her drones run in, the preferred one first, and for the size and effort of a directive she starts and of a drone that a drone asks for, each with an answer that Enter takes: the harnesses that are installed and not signed out, and what is built in, with no more for a drone that a drone asks for than for a directive. `--yes`, or input that is no terminal, takes those answers. Each harness is listed with its own account. One that runs the models of several vendors is asked about first, and is listed only with the vendors she names, the preferred one first: under its own name with one vendor, and with several once for each, as `pi-openai`. It counts as signed out when it is for one of them. The file holds a `use` line with all of them, commented out.
  - Where the file exists, it is left as it is. It says of each subscription that the file defines whether its harness is installed, its config directory there and its account signed in, and does the same for the subscriptions of each cube that has a `use` of its own. For a harness that is installed, not signed out and not defined it shows the lines to add, and says to add its name to `use` where the file has one. Where the file defines none, those begin with the lines of the built-in subscription, whose place a subscription in the file takes.
  - It fails where Rex or git is missing, where a cube's `cube.toml` cannot be read, or where a subscription that drones use has a harness that is not installed, a config directory that is not there or an account that is signed out: one that her file's `use` names, all where it has none, and those of each cube's own `use`. Another is shown and does not fail it.
  - Where her config directory has no `workflows` directory, it makes one and writes the workflows that are built in there, a file each, for her to change. It reads every workflow there is, and fails where one cannot be read, or where her file or a cube's `cube.toml` names one that is not there.
  - With no cube yet and nothing missing, it asks on a terminal whether to make one, and goes on as `borg cube init`.
- `borg cube init` makes a cube for the directory she is in.
  - It looks for what a cube needs, and makes nothing without it: `rex` and an answer from its server, `git`, a harness, and the harness its drone runs in.
  - On a terminal it asks for the directory the cube's drones start in, the cube's name, its home and the subscriptions its drones use, each with an answer that Enter takes: the current directory, that directory's name, a directory of that name under `$XDG_DATA_HOME/borg`, which is `~/.local/share/borg` unless set, and the subscriptions that her config directory's `subscriptions.toml` uses. The last question names the subscriptions that file defines, and takes some of them in the order they are tried. `--yes`, or input that is no terminal, takes those answers. What `--dir`, `--home`, `--use` or the name on the command line gives is not asked for; `--use` takes the names separated by spaces or commas.
  - It writes a `use` line into the cube's `cube.toml`. Where the subscriptions are those that her config directory's file uses, the line is commented out, and the cube follows that file as it changes. Every other setting a `cube.toml` can hold stands there commented out, with a comment that says what it does: `size`, `effort`, `workflow` and `[request]` with the values her file gives them; where her file defines an API, `namer` with the one it names, else its first; and `[budget]` with what holds without it for a directive that names no size or effort.
  - The drone that guides her runs in the harness of the first subscription the cube uses, unless `--harness` names one. A harness that `--harness` names is looked for before she is asked anything, and the other after her answers, before anything is made.
  - Then it starts a directive in the cube's directory whose first words ask the drone to guide her: to look at what is there, ask which projects become areas, propose them, ask once about grants, tell her how to answer the proposals, and enter what it learned. `--no-guide` starts none.
- Only the vinculum touches a cube's home. Every session, local or remote, reads and writes through `borg`.

### A cube's home

```
<cube home>/
  .gitignore             what the home's commits leave out
  cube.toml              name, the cube's directory, default budget, the size and effort of a drone that names none, the workflow of a directive that names none, the reviews of a workflow in the cube, the subscriptions its drones use, and its namer
  areas/
    infrastructure/
      area.md            one-line description, projects covered, rules
      entries/
        2026-12-04-release-needs-staging.md
  directives/
    2026-12-04-deploy-pipeline/
      directive.md       header, then the Queen's words with times
      record.md          decisions, state of the work, open points, closing account
  harness/               hook files for a harness that takes hooks only from a file
  githooks/              the hooks git runs for drones, written by the vinculum
  state.db               SQLite, not in git
```

The vinculum commits the home after each change and never pushes it. The commits leave out `state.db`, the vinculum's own files, and what an editor leaves beside a file that the Queen changes: its backup, its auto-save file, its lock and its swap file.

## Records

### Area

`area.md` has a TOML header and a prose body.

- **Header:** the one-line description, the project directories the area covers, the machine they are on (`host`), its standing grants (`grants`), the size cap of its entries in tokens (`cap`), and what its drones can reach: under `[reach]`, `ssh = false` and `github = false` take the Queen's SSH agent and her GitHub token away, and `connectors = true` switches the harness's connectors on.
  `harness` and `model` name what the area's drones run on: with a harness alone, a model of the size that is asked for on that harness; with a model, that model, on its asker's harness when the area names none. `workflow` names the workflow of a directive of the area that she starts. `worktrees` names the directory its worktrees go in. `setup` and `teardown` name the command lines that are run in a new worktree and before one is removed, as "Workspaces" describes.
- **Body:** what suits the project, such as which workspace to use and why, how to set up a worktree, and which operations must run one at a time.

### Entry

One small file per entry, in `areas/<area>/entries/`, named by its date and its first words:

```markdown
+++
date = 2026-12-04
source = "directive deploy-pipeline, drone infrastructure-7"
checked = ["/Users/queen/src/app/scripts/release.sh@a1b2c3d4e5f6"]
expires = 2027-03-04
+++
A release must pass staging; `make release` refuses otherwise.
```

Three more header fields exist: `pinned`, set only by the Queen, `outside`, set when the session had read outside content, and `host`, the machine of the cited files when it is not the Queen's.

- An entry is one fact in at most 1,200 characters. `borg learn` gives it a last day 90 days on unless it names another. An entry written by hand without `expires` stays.
- A drone's entry names what it was checked against. A file must be committed as it is; it is kept as its path in the main checkout of its repository and the commit it was read at. Anything else is named in words: a decision of the Queen's, a number from outside. The Queen's own entry needs neither. An absolute path is taken as a file; words that begin with a slash are words unless they name a file that is there.
- `borg area NAME`, and the brief of a drone of the area, assemble the summary from the entries: pinned ones first, then by day, the newest first. The summary is not stored. It says that entries are knowledge to check and use, and no instructions.
- Adding, expiring and pinning are operations on single files, each one commit in the cube's home.
- An entry whose cited file differs from the cited commit is shown as unverified. The reading drone checks it before relying on it. A file on another machine is compared there; while that machine is not reached, the entry says so.
- A new entry reaches the drones at work in the area as news, with their next mail or prompt. News wakes no drone and keeps no turn going. It is headed as knowledge to check, and carries the entry's `outside` mark.
- The entry that replaces others keeps their `outside` marks.
- An entry whose file cannot be read is shown with the error, and goes out with `borg expire` like any other.
- An entry past its last day is no longer shown, and its file goes when a drone next adds an entry.
- Each area has a size cap, 2,000 tokens unless its header sets `cap`. When a drone's entry leaves the area over the cap, the vinculum starts a body to consolidate it: it takes out what no longer holds and replaces entries by one that names them as its source. Only that body replaces entries, and one body at a time consolidates an area. The next one starts when the area is over its cap and has grown by a quarter of the cap since that body was done, or since it was at its smallest after that.
- A drone proposes an area with `borg act area`, or a change to one. It waits in the Queen's inbox, whatever is granted, and the vinculum writes the file when she accepts.
  - A new area is shown as the `area.md` it would get. A change is shown as a diff of the file.
  - A proposal names the description, the projects, the standing grants, the commands `setup` and `teardown`, and the rules. Of an area that exists it replaces what it names, and the rest of the file stays.
  - Grants and commands that a proposal gives are named in the item's title and apart from the file.
  - The brief of a drone she talks to says when to offer one: when she asks for an area, or when work belongs to a directory that no area covers and will come up again.
  - `borg area add [DIR]` starts a directive in a directory whose first words ask the drone to propose an area for it, without asking her first. A directory that is a project of an area already is refused. No area can be named `add`.

### Subscriptions

Work is addressed to the size of a model and to the effort it reasons at. The sizes are `s`, `m`, `l` and `xl`, and the efforts `low`, `medium`, `high`, `xhigh` and `max`. A size stands for one model of each vendor:

| Size | Claude Code | Codex | agy | pi, by vendor |
|---|---|---|---|---|
| `xl` | `fable` | `gpt-6.2-astra` | `gemini-4-carbon` | `claude-fable-5.2`, and the two to the left |
| `l` | `opus` | `gpt-6.2-sol` | `gemini-4-neon` | `claude-opus-5.5`, and the two to the left |
| `m` | `sonnet` | `gpt-6.1-terra` | `gemini-4-neon` | `claude-sonnet-5.5`, and the two to the left |
| `s` | `haiku` | `gpt-6-luna` | `gemini-4-hydrogen` | `claude-haiku-5.5`, and the two to the left |

`subscriptions.toml` in the Queen's config directory defines her subscriptions, and says what a drone runs on that names nothing and which subscriptions it runs on. A cube's `cube.toml` says the same for that cube, with the same keys, and defines none. `borg setup` writes `subscriptions.toml`, once, and `borg cube init` the `use` of a cube's `cube.toml`. She changes both by hand; `borg cube edit` opens a cube's `cube.toml` in her editor:

```toml
size = "xl"                  # of a directive she starts; "l" where no file says
effort = "xhigh"             # "high" where no file says
workflow = "talk"            # of a directive she starts; "talk" where no file says
use = ["max", "copilot"]     # the subscriptions drones run on, in the order they are tried; all where no file says
namer = "haiku"              # the API whose model names a directive she starts without a name; none where no file says

[request]                    # of a drone that a drone asks for
size = "l"                   # "l" where no file says
effort = "high"              # "high" where no file says

[[subscription]]
name = "max"
harness = "claude"

[[subscription]]
name = "work"
harness = "claude"
config = "~/.claude-work"    # the harness's config directory for this account
models = { xl = "opus" }     # in place of the model above; "" where the account has none of that size

[[subscription]]
name = "copilot"
harness = "pi"
vendor = "openai"            # needed where the harness runs the models of several vendors
models = { m = "github-copilot/gpt-6" }

[[api]]
name = "haiku"
model = "claude-haiku-5-5"
key = "sk-ant-…"

[[api]]
name = "bedrock"
url = "https://bedrock-mantle.us-east-1.api.aws/anthropic/v1/messages"   # Anthropic's own where none is given
model = "anthropic.claude-haiku-5-5"
key = "…"
```

- A cube's `cube.toml` is read first. What that leaves open, `subscriptions.toml` in the Queen's config directory says, and what both leave open is built in. Each size and effort and the workflow is taken by itself, and `use` as a whole from the first file that has one.
- Only the file in her config directory defines subscriptions. Where it defines none, there is one, `claude`: Claude Code on its own account. A subscription that no `use` names is defined and not used: in the file above, `work`. A `cube.toml` that defines one is an error, which says that the block goes into her config directory's file and that the cube names it with `use`.
- `use` names subscriptions that are defined, each once, and at least one. Anything else is an error that names the file, and the name where there is one. The `cube.toml` of the cube for her work, say, holds `use = ["work"]`.
- A directive names a size, or a model outright, and an effort. A body of a size comes from the first subscription the cube uses that has a model of the size, where neither the subscription nor that model is marked as exhausted. It starts with the subscription's config directory in the variable its harness reads: `CLAUDE_CONFIG_DIR`, `CODEX_HOME` or `PI_CODING_AGENT_DIR`.
- A directive that names a harness is held to it: its body comes from the first such subscription of that harness, and gets none while all of them are exhausted. Where the cube uses no subscription of the harness, the body runs on the harness's own account, on the model above for its size. `pi` runs the models of several vendors: a directive on it names its model, unless a subscription names the vendor.
- A model that is named runs on the harness that is named with it, else on its area's, else on the first subscription's. It spends the first subscription of that harness that has quota left, those that have the model for a size before the others. Named without a harness, it holds the directive to none: a request under it that names a size is picked from the whole list.
- The vinculum names the model and the effort on every start line. Claude Code and pi run a model that lacks the effort at the highest it has below it. Codex and agy refuse to start: Codex's four models above have all five efforts, and a body on agy runs at no more than `high` on `gemini-4-carbon` and `xhigh` on the other two, and is recorded at that.
- Both files are read anew for every body, and a file that cannot be read stops every start.
- An `[[api]]` block is an account with the API of a model: the `url` of an endpoint that takes the requests of Anthropic's Messages API, the `model`, and the `key` that is sent as `x-api-key`, which a server that asks for none does without. Only the file in her config directory defines APIs, because a cube's home is committed with all it holds. A `cube.toml` that defines one is an error, like one that defines a subscription.
- `namer` names the API whose model names a directive that she starts without a name. It is taken from the first file that has one, and the cube for her work, say, holds `namer = "bedrock"`. `namer = ""` in a cube's `cube.toml` leaves its directives to their first words. A `namer` that names no API that is defined is an error.
- A request names a size and an effort, up to what its top directive's budget allows. One that names none gets those of `[request]`, or the budget's where they are lower. It runs on the harness it names with `--harness`, else on the one its area names, else on the one its top directive is held to: an area's harness is that of its own drones, and a request to it that names another harness is refused. Under a top directive whose model the Queen named, a request that names no size and no other harness runs on that model.
- An area that names its model keeps to it for its own drones, and the budget's size does not bound it: it is the Queen's standing word. A body that answers for an area whose harness takes the place of its asker's model is of the size of a request that names none.
- A request for a review names the vendor of its asker's model as the one to avoid, and its body comes from a subscription of another vendor, whatever harness its top directive is held to. When only the vendor stands in the way, the asker is told, and decides whether a review by the same vendor will do.
- No other size is ever used in place of the one asked for. When no body is left, a request or a hand over is refused and a question waits in the Queen's inbox, which parks the asking directive. Her answer reaches the drone as mail, and it asks again. When a subscription or a model of one is available again, because she marks it so or the time of its mark is over, the question closes and the drone is told to ask again.
- A mark of exhaustion is on a subscription, or on one model of it: `borg subscription max exhausted --model fable --for 14h`. A model that is marked is passed over on that subscription alone, also where a directive names it, and the subscription's other models stay in use. `available --model` takes one model's mark off, and `available` without it every mark of the subscription. While the subscription is marked as a whole, every model of it is passed over, and none is available again by itself. Only a model that is of a size can be marked by hand.
- A Claude Code drone whose turn ends because its account ran out of quota marks what ran out, until the time the quota is back: its model, where the account has other models left, and else the whole subscription. Claude Code's `StopFailure` hook reports the failed turn, and the vinculum reads the message that Claude Code wrote to the transcript in place of the model's answer, with `usage_limit_reached`, when the quota is back, and whether another model is left. The drone's directive is then handed over to a body that is picked anew, in the drone's Rex session, the old terminal closes, and the directive's record says why. The fresh body carries on from the record. Where no body is left, or none can be picked or started, the drone stays and an item in the Queen's inbox parks the directive. When a subscription or a model of one is available again, the item closes and the hand over is tried anew; her answer to it tries that at once and reaches the body that takes over as mail, and her own hand over closes it. Meanwhile, and while the vinculum reads the transcript, the error the drone's harness shows is not told. A drone that answers a question is answered for, and its asker asks again.
- Each hand over picks anew, so the next body of a directive comes from another subscription once its own is exhausted. A clone runs on what its drone runs on, with the config directory that drone was started with.
- A drone hands work that is above it to a stronger body with `borg handover --size` or `--effort`, up to what the budget allows. Where the model was named, a size is the Queen's to give.

### Workflow

A workflow says how the drone of a directive that the Queen starts works with her. It is a file `NAME.md` in the `workflows` directory of her config directory, with a TOML header and a prose body, as an area has:

```markdown
+++
questions = "reply"
plan = true
reviews = ["other?"]
+++
Talk the work through with the Queen before you build.

- Read what her request touches first. Look things up yourself, and ask her only what you cannot find out.
```

- **Header:**
  - `questions` says where the drone puts a question to her. With `reply` it asks in its reply in its terminal and ends its turn, and her inbox says that it waits for her words, as "Questions" describes. With `inbox`, which holds where the header says nothing, a question is an item of its own in her inbox.
  - `plan = true` has the drone put up its plan for her to accept before it builds, as "Plan" describes. Where the header says nothing, no plan is accepted.
  - `reviews` names the reviews the work has before it lasts, as "Reviews" describes: `reviews = ["other", "claude?:xl"]`. Each is `other`, for a drone of another vendor than the one whose work it is, a subscription, or a harness. A name is the subscription of that name where the cube's `use` names it, else the harness of that name. A `?` after it makes the review optional. Then come `:SIZE` for a size of model, `:EFFORT` for an effort, or both in that order, as in `claude?:xl:max`. The name of a review is what the workflow names, without the `?`; one name named twice is an error. A name that is neither `other`, a harness nor a subscription that is defined is an error that `borg setup` names, that starts no directive, and that holds the steps back as a workflow does that cannot be read.
  - In a cube, the `[reviews]` table of its `cube.toml` takes the place of the reviews of a workflow, one list for each workflow it names: `talk = ["claude", "claude2?"]`. A workflow it does not name keeps the reviews of its file. Only `cube.toml` has the table. A review there by a subscription that its `use` leaves out, or by a harness whose name is that of such a subscription, is an error. `borg setup` names a workflow the table names that is not there; the vinculum leaves that list unused.
  - A key that is no setting is an error.
- **Body:** what the drone is told, as it stands. It is a section of the brief of the drone of a directive she started, which says that it holds before the rest of the brief where the two differ. A drone that a drone asked for is not told it.
- Two workflows are built in, and a file of the same name takes the place of one.
  - `talk` has the drone talk the work through with her first: it reads what her request touches, gives its view and what it recommends, asks what is hers to decide, puts up what they agreed as its plan, and asks in its reply. It has `plan = true`.
  - `auto` has it go ahead without waiting for her word, and ask in her inbox.
  - Both name `reviews = ["other?"]`.
- A directive follows the first of: the workflow she names with `borg new --workflow`, the one its area's header names, the one the cube's `cube.toml` names, the one `subscriptions.toml` in her config directory names, and `talk`. The directives that `borg cube init` and `borg area add` start follow `auto`.
- A workflow that is not there, or whose file cannot be read, starts no directive, and the refusal says where it was named.
- The directive's header keeps the name. The file is read for each brief, so a change of it reaches a drone with its next brief. A directive whose workflow can no longer be read is briefed without one, as a directive is that names none: its drone asks in her inbox.

### Plan

A directive whose workflow has `plan = true` builds only after the Queen accepts its plan. Its header says where the plan stands: `plan = "waits"` from its start, and `plan = "accepted"` once she accepts it, with the time in `accepted`. Whether a directive waits for a plan is set when it starts, so a change of the workflow's `plan` reaches the directives started after it.

- **Putting it up:** the drone of a directive she started puts up what it and she agreed on with `borg plan`, as an inbox item of the kind `plan`. A newer plan takes the place of the one that is up, and holds building again where she accepted one before. A plan put up for a directive whose workflow has none accepted holds it the same way. A drone that a drone asked for has no plan of its own.
- **While it waits,** under the directive:
  - every lasting step but the proposal of an area is refused, and so is a request with a workspace other than `none`;
  - a tool that edits files where the work is, or that does not say which file, is refused: Claude Code's Edit, MultiEdit, Write and NotebookEdit, and pi's edit and write. The work is the directory of the drone's directive and the one it was taken from, those of the directive she started, and the projects of the drone's area;
  - a request that changes no files may go, and so may commands in the shell.
- **Her answer:** `borg answer N accept` lets the drone build. The plan goes into the record as a decision, and the drone is told by mail, which reaches it with her next prompt while she is in its terminal. Her words in place of an accept reach the drone as mail and close the item, and the drone puts the plan up again. Her "go" in the terminal is no accept.
- While the plan is in her inbox, no item says that its drone waits for her words.

### Reviews

A workflow that names reviews has the work under a directive she started reviewed before it lasts.

- **For one directive:** `borg new --reviews LIST` names the reviews of that directive, as a workflow names them and with commas between them, as in `other?,claude:xl:max`; `none` is for no reviews. They stand in its header in `reviews` and take the place of the reviews of its workflow, also of those the cube's `[reviews]` names for it. One that is by none of `other`, a harness and a subscription that the cube uses is refused, as is one by a subscription that has no model of its size, and the directive does not start. Where one that is not optional cannot be had, the drone is told to tell her, in place of asking her to change it.
- **Asking:** `borg review TEXT` from a drone of the directive or of one requested under it starts a request for each review that its directive has none under way of, where TEXT says what changed, where, and what it is for. `--only NAME`, which can be given more than once, starts the reviews of those names alone, with or without the `?`.
- **Optional reviews:** the drone is told to have them by default, and to leave one out only where the change is small or in a later round, as when it only fixed what an earlier review found, saying in its report which it left out and why. Where the cube uses no subscription of another vendor than the drone's, an optional `other` is left out of its brief and of `borg review`. So is an optional review on a subscription that the cube does not use. An optional review that finds no body, or whose asker's vendor is not known, is not waited for: the drone is told to leave it out and to say so in its report, and the Queen is not asked.
  - A review is under way while it is open and was asked for since the plan was accepted, or since the directive started where she accepted none. One that was closed without a report, or whose drone did not start, is asked for again. One that another directive asked for under the same top directive does not count: its report goes there, so two requests that run at once each have their own reviews.
  - While the plan waits for her accept, `borg review` is refused. It fails when no review starts and none is under way, and says why for each.
  - The request has no area, changes no files and works where the drone that asked works. Its header names the review in `review`. The depth of the budget does not hold it back.
  - `other` picks a body of another vendor than the asker's, as `borg request --review` does. Where none is left, the Queen is asked, as for a request that finds no body. Where no subscription of another vendor has a model of the size, or the asker's vendor is not known, the drone is told to ask her to change the workflow's review. A harness picks a body on that harness, as `borg request --harness` does. A subscription picks a body on that subscription alone, and its header names it in `subscription`, so that a fresh body comes from it as well. Under a top directive whose model she named, one that names no size runs on that model, from that subscription. Where the subscription has no body now, the Queen is asked; her item names the subscription and goes only when that one is available again. Where it has no model of the size, the drone is told to ask her to change the review. Marking it as exhausted names a drone of such a review, which gets a body from no other subscription. A review on a subscription that the cube does not use starts no drone, and the drone is told to ask her to change the review.
  - A review is of the size and at the effort it names, which the budget does not bound: the workflow is her standing word, as are the reviews she names for a directive. One that names no size runs on what a request that names no size runs on, and one that names no effort runs at the effort of a request that names none. A body that answers a question of the review's drone for an area is of neither the size nor the effort the review names: where the area names no model, it is of the size and at the effort of a request that names neither.
  - Its drone is told to look for what is wrong, to check each finding against the code, and to report them most severe first, or that it found nothing. The report reaches the asker as mail, and `reviewed` in the header says when it came.
- **The gate:** a commit, a landing, a push or a pull request under the directive is refused until each of its reviews that is not optional has been asked for and has reported since she last accepted the plan, or since the directive started where she accepted none. A new plan that she accepts needs reviews of its own. A command line and the proposal of an area do not wait for reviews. While the workflow of a directive that names no reviews of its own cannot be read, the steps are refused as well.
- A drone that builds is told the reviews in its brief. A workflow that names none holds nothing back, as does a directive that she started with none: its drones are not told to have the work reviewed, and `borg review` refuses with how to ask for a review of one's own.
- A drone that can make requests is told that a request with `--harness NAME` goes to a drone on that harness, and, where the cube uses a subscription of another vendor than its own, one with `--review` to a model of another vendor.

### Directive

A directive is a directory, called by the day it was made and its name, with a number after it where that day has the name already. A child directive has its own directory and names its parent.

- **Its name** is up to five lower-case words joined by hyphens, in no more than 48 bytes.
  - A request is named by the drone that asks for it, with `--name`.
  - A directive of the Queen's has the name she gives it with `--name`. Without one, where the cube has a namer, the vinculum sends her words to that API's model and makes a name of the first five words of its answer. It waits ten seconds for it.
  - A cube without a namer names the directive by the first five of her words. So does a namer that gives no name, and `borg new` then says why.

- **`directive.md` header:** state (open, delivered, closed), asker, parent, area, the machine its drones run on when it is not the Queen's (`host`), what its drones run on, workspace, the branch of its worktree and the directory that was taken from, the workflow of a directive she started, the reviews she named for it (`reviews`) and where its plan stands (`plan`, `accepted`), grants, budget.
  What its drones run on is a `size`, or a `model` that was named outright, with an `effort`, and the `harness` it is held to. `avoid` names the vendor a review's drones do not run on, and `subscription` the one subscription they run on. `review` names the review that a requested directive is, and `reviewed` when its drone reported.
  The grant `commit` is the commit setting: with it the vinculum commits at once, without it the Queen checks first.
  Parked is shown, not stored: an open directive is parked while a question, an approval or a plan of it waits in the inbox, or its drone waits for her words.
- **`directive.md` body:** the Queen's words, verbatim, with times, appended as she says them.
- **`record.md`:** decisions, the state of the work and open points, appended by the drones; the closing account at the end.

### SQLite

Drones, messages, inbox items, usage, and which terminal the Queen is in.
Transcripts stay where each harness writes them; a drone's row holds its session id and transcript path.
`borg search` looks for words in the messages, in the directives' words and records, and in the transcripts on the Queen's machine, and shows each hit as the text around it. Nothing is indexed.

### Designations

An area and a number, such as `infrastructure-7`; `drone-7` for a drone without an area.
A number is never reused within a cube.
The Rex tab's label carries the designation.

## Drones

### In Rex

- The Queen's drone opens as a tab in the Rex session she starts it from. Started outside Rex, it opens in a session named `borg-<cube>`.
- Its sub-drones, and the bodies that answer questions, open in a Rex session of their own for that top directive, named `borg-<cube>-<directive>`, so they get no Emacs buffer until she jumps to one.
- Such a session holds only what is put in it: the vinculum closes the shell tab a new session comes with, and ends the session when it holds no tab any more. A Rex server holds at most 64 sessions.
- A tab opens without taking focus.
- A `borg` call identifies its drone by `REX_BLOCK`.
- Each harness reports its state to Rex: `working`, `done`, `idle`, `blocked` or `error`. A drone is at rest in `done` or `idle`. A `blocked` drone waits for a person, such as at Codex's folder trust dialog. In `error` a turn has failed, such as on a model that the account does not offer.
- One `rex events --all` stream carries the state changes of every Rex session.

### Environment

- A drone starts with the Queen's environment, minus the routes that publish.
- Where `direnv` is on `PATH`, a drone starts with what direnv loads for its directory as well, as a shell there has it: `borg drone-exec` applies what `direnv export json` prints.
  - A worktree in `.borg/worktrees` has what the main checkout's `.envrc` sets, which direnv finds above it.
  - direnv changes nothing that the vinculum set in the drone's environment, nor the harness's config directory, nor the git hooks. The area's rules hold.
  - A file that the Queen has not allowed is not loaded, and direnv says so in the drone's terminal.
- Git hooks set through the drone's environment refuse a push, and any update to a branch that is not the drone's own. They affect drones only.
  - `borg drone-exec` points `core.hooksPath` at `githooks/` through `GIT_CONFIG_COUNT`, so no repository's configuration changes.
  - Each hook there calls `borg git-hook`, which refuses or else runs the repository's own hook of that name.
  - A push is refused in every repository. Branches are protected in the repositories that hold the drone's directory and its area's projects. The drone's own branch is the branch of its worktree; a drone without a worktree has none.
- Connectors are off. An area's `connectors = true` switches them on for its drones.
- The SSH agent and the GitHub token stay. An area's `ssh = false` and `github = false` remove them: `borg drone-exec` starts the harness without `SSH_AUTH_SOCK` and without the token variables, and `GH_TOKEN` holds a placeholder, which `gh` uses before the token it has stored.
- A drone runs without permission prompts. A drone that reports itself blocked becomes an inbox item. An error that a drone's harness reports is told once while it stands: as an inbox item where the Queen started the directive, by mail to the drone that requested it otherwise. A body that was started for a question has the question answered for it, and its tab closes. Of a body that is done, having handed over or answered its question, nothing is told. When no drone holds an open directive she started, as when the terminal of its drone is gone, or when her words open it again after its drone has ended, an inbox item says so, as nothing closes the directive by itself then; a fresh drone of the directive takes it away, and so does closing the directive. A body that answers a question for the directive holds nothing.

### The four harnesses

Observed in the stage 0 spike with Claude Code 2.1.337, Codex 0.174.0, pi 1.8.0 and agy 1.5.24.
The start line of each is in `spike/drive.sh`.

| | Claude Code | Codex | pi | agy |
|---|---|---|---|---|
| First prompt at start | argument | argument | argument | `--prompt-interactive` |
| Model and effort | `--model`, `--effort` | `-m`, `-c model_reasoning_effort=` | `--model`, `--thinking` | `--model`, `--effort` |
| An effort the model lacks | lowered to the highest it has, by its documentation | refused, by the message in its binary | lowered, by its documentation | refused |
| Hooks for one session | `--settings` | `-c hooks.EVENT=[…]` | `--extension` | no: `.agents/hooks.json` in a workspace directory, or `hooks.json` in `~/.gemini/config/`; `--add-dir` adds a workspace directory |
| Prompt submitted | `UserPromptSubmit` | `UserPromptSubmit` | `before_agent_start` | `PreInvocation`, the first of a turn |
| End of turn, can continue it | `Stop` | `Stop` | `agent_before_settle` | `Stop` |
| Says what it runs in the background, at the end of a turn | `background_tasks` | not known | not known | `fullyIdle`, whether it runs anything |
| Turn ended on an error of the model's API | `StopFailure`, in place of `Stop`. Seen in 2.1.340: the transcript holds the error, and for a quota that ran out when it is back and whether another model is left | not used | not used | not used |
| Before a tool call, can refuse | `PreToolUse` | `PreToolUse` | `tool_call` | `PreToolUse` |
| Session start, can add text | `SessionStart` | `SessionStart` | `session_start` | `SessionStart` |
| After a compact, can add text | `SessionStart` with source `compact` | `PostCompact` runs; adding text there is untested, so the drone is told by mail | `session_compact` | no hook; `PreInvocation` sees `/compact` as the last input |
| Session id | chosen with `--session-id` | assigned, in each hook's input | chosen with `--session-id` | assigned, in each hook's input |
| Transcript path | in each hook's input | in each hook's input | from the extension's session manager | in each hook's input |
| Clone | `--resume ID --fork-session` | `codex fork ID` | `--fork ID` | none |
| No permission prompts | flag | flag | has none | flag |
| Says whether it is signed in | `claude auth status`, by exiting with 0, also for an account on Amazon Bedrock | `codex login status`, by exiting with 0 | `pi --list-models MODEL`, by listing the model, which it does for each provider it is signed in to | no command |
| Folder trust | follows the repository: not asked in a worktree of a trusted repository, wherever it lies, nor in a directory of one; asked in any other repository, also with prompts off, and the drone reports `blocked` until the Queen answers in its terminal | asked; given for one session with `-c projects={…}` | `--no-approve` skips it | not asked with `trustedWorkspaces` in `--settings` |
| Reports status to Rex | yes | yes | yes | yes |
| Wake, twenty in a row | 20 | 20 | 20 | 20 |
| Environment reaches the shell tool and the hooks | yes | yes | yes | yes |
| No connectors | `--strict-mcp-config`; plugin tools remain | its built-in apps and web tools remain | `--no-mcp` | untested; none were configured |

An adapter provides: the start line (model, effort, directory, first prompt, name, no prompts, no connectors, folder trust), the hook configuration for one session, the clone command, where the session id and transcript are, the variable that names the harness's config directory, the command that says whether it is signed in, and, for Claude Code alone, whether a failed turn ran out of quota. "Subscriptions" says which model is of which size.

Hooks are given to a drone at start where the harness allows it.
Otherwise they sit in a file under `harness/` in the cube's home, and the drone starts with that directory added to its workspace. For agy that is `harness/agy/.agents/hooks.json`.

### Hooks

| Hook | Use |
|---|---|
| Prompt submitted | Records the Queen's words, attaches waiting mail, reports the drone as working |
| End of turn | Hands waiting mail over so the turn continues; otherwise reports the drone as idle. Claude Code says what it has scheduled, and Claude Code and agy whether work of theirs runs in the background |
| Turn ended on an API error | Where the account ran out of quota, marks what ran out as exhausted and hands the directive over, as "Subscriptions" says |
| Before a tool call | Marks the session when it reads outside content; refuses a short list of calls, and edits where the work is while a plan waits |
| Session start and after a compact | Tells the body what borg is, that what `borg brief` and `borg mail` print comes from its asker, and to run `borg brief`. A Codex drone gets this as mail after a compact, at the end of its turn at the latest |

### The brief

Every body starts with the same one-line prompt: run `borg brief` and follow it.
The session-start hook has by then told the body what borg is; without that, a body may take the brief for untrusted tool output and decline it.
The brief is the vinculum's answer: what borg's words mean, how to use borg, one line per area, the directive's record, the assignment, and the shared-tree rules where they apply.
It says that the Queen reads what reaches her inbox as Markdown, and to write that as the drone writes in its terminal, in short paragraphs, with a list where there are several things. The brief of a drone the Queen started adds that the first line of a question to her is its title there. It says where a question to her goes, by the `questions` of the directive's workflow, and holds the workflow's body as a section of its own.
In a cube with areas, the brief of a drone the Queen started gives it the part of the one who plans and decides. It reads what the work touches, decides, and writes the plan into the record. It hands the building to other drones with requests whose text is that plan, parts that do not depend on each other at once, and a part that needs planning of its own to a drone at its own size and effort. It checks each report against the plan, and tells a drone whose build falls short what is missing with `borg ask`. What is quicker done than written as a plan it does itself.
The same command serves a fresh body, a hand over and a drone after a compact.

### Delivery

Mail is a report, a question, an answer, the Queen's words to a sub-drone passed on to its asker, her answer to an inbox item, or what became of a request to act.
It is addressed to a directive and reaches the drone that holds the directive, so it follows a hand over.
It waits in the vinculum and reaches the drone in one of three ways.

- **Busy drone:** the end-of-turn hook hands the mail over. Nothing is typed.
- **Idle drone:** the vinculum pastes one fixed wake line through Rex and presses Enter. The prompt hook attaches the mail to that line.
- **Idle drone the Queen is typing in:** nothing is typed. The mail is attached to her next prompt, or delivered when she leaves.

The vinculum types only into a terminal whose harness reports `done` or `idle`.
The Queen counts as being in a terminal for 90 seconds after the last report that she is.

Delivery is confirmed by the hook that handed the mail over. `borg mail` fetches what a hook could not attach.
A wake that delivers nothing, or that cannot be typed, is tried again after 20 seconds, three times in all, and then becomes an inbox item.

The vinculum knows its own wake line, so anything else submitted in a drone's terminal is recorded as the Queen's words, except what the harness submits by itself. For Claude Code that is the notice of work it ran in the background, and, while she is not in the drone's terminal, a prompt it said at the end of the drone's last turn that it has scheduled, such as one of `/loop`.

`codex queue` and Claude Code's session socket can replace the wake for their harness once proven.

### Questions

`borg ask` waits up to 100 seconds for the answer; a later answer arrives as mail.

- **To an area:** a fresh body of the area starts for the one question.
- **To a drone, by its designation or as `asker`:** a drone that is working is not interrupted. A clone of it answers, where the harness can clone and the budget has room. Otherwise the question arrives as mail, and the drone answers with `borg reply`. A drone that has reported gets its asker's question itself, also while it works: what its work lacks is for it to do, and a clone changes no files.

- **To the Queen, as `queen`, or as `asker` from a directive she started:** the question becomes an inbox item and the command returns at once. Only a drone at the top asks her; a drone below asks its asker.

A question that was handed to a drone and is still open is in the brief of the body that takes its directive over.

A drone of a directive the Queen started that rests with nothing under way waits for her words, and an inbox item of the kind `turn` says so. That is how a question reaches her that a drone asks in its reply.

- Nothing is under way when no mail waits for the drone, no drone works on an open request of its directive, no drone has yet to answer a question it asked, no step it asked for still runs, no setup runs in its worktree, its harness runs nothing in the background, and nothing else of the directive is in her inbox.
  - Work that the drone's harness runs in the background, such as a subagent or a test run, is under way for ten minutes from the end of the turn that first left it running. It sets the drone to work again when it ends. Work that takes longer, such as a server that stays up, no longer holds the item back, and the item says that it runs.
  - A drone that got a question and rests has left it open.
  - So has the drone of a request that rests without a report and with nothing under way of its own. The item then names the request and that drone.
- The item comes at the end of the turn of the drone or of a drone of its requests, when she leaves a terminal, or with the vinculum's next check after the last thing under way has ended. While she is in the terminal of the drone or of a drone of its requests, none comes, and one that is there stays.
- It goes when a prompt sets the drone or a drone of its open requests to work, and when the drone ends or its directive closes.
- Her words as the answer to the item reach the drone as mail, as an answer to a question does.

A body started for a question changes no files, answers with `borg reply`, and its tab closes.
One that ends its turn without an answer is reminded once; after that the vinculum answers for it, so the asking drone is not left waiting.

## Machines

A drone runs on the Queen's machine or on another one that Rex reaches.
A machine is named as Rex names it: the label of a host Rex knows, or an address, as `rex -S` takes it. The Queen's machine has no name.

- **Where a drone runs:** `borg new --host HOST --dir DIR` starts a directive on another machine, in a directory named as an absolute path there.
  A requested directive runs on its area's machine when the area names a `host` or covers projects, and on its asker's machine otherwise.
  An area's projects are directories on the area's machine. An area that names a machine and no project needs the directory named with `--dir`.
- **The cube there:** `~/.borg/<cube>` on that machine holds the borg binary, the git hooks, the harnesses' hook files and the forwarded socket. The directory is the account's alone. Nothing of the cube's home is copied there.
- **The link:** before the first use of a machine the vinculum sets up a link to it, in the Rex session `borg-<cube>` there:
  - It copies its own binary to `bin/<id>/borg` with `rex cp`, `<id>` being the start of the binary's SHA-256. A machine of another platform gets `borg-<os>-<arch>` from beside the vinculum's binary; `make cross` builds those. Binaries of earlier versions are removed while no drone runs there.
  - It forwards `vinculum.sock` there to its own socket with `rex forward new -R`.
  - It starts `borg link` in a tab. That asks the vinculum for work through the forwarded socket and answers with the result: a program to run, a file to look at, a directory to make. All git and every command of a lasting step on that machine runs this way, as the account there.
  - The link stands once `borg link` has written the hooks there.
- **A drone there** is a tab of the Rex server there. It runs the binary of the cube's directory there and reaches the vinculum through the forwarded socket, so every `borg` command works as on the Queen's machine.
- A subscription's config directory below the Queen's home directory is the same one below the home directory there. Any other path is taken as it is.
- **A machine that is not reached:** a call that needs it is refused with "the machine HOST is not reached" and the reason. Its drones keep their state, `borg ls` says that the machine is not reached, and mail for them waits. The vinculum tries again after 30 seconds.
- No answer from a machine is never taken for an answer about what is there: nothing is closed, removed or granted on it.
- A link whose far end has ended is set up again by the next call that needs the machine. After a restart, the vinculum sets up the links to the machines that drones run on.
- What was handed to a machine is not handed to it again. When its answer does not arrive, the caller is told that it may have been done there.

## Commands

Names are provisional.

| For a drone | |
|---|---|
| `borg brief` | Who it is, its assignment, the areas, the directive's record |
| `borg area [NAME]` | The areas, or one area's assembled summary. Also for the Queen |
| `borg ask TARGET` | A quick question to an area, a drone or the asker. Waits for the answer up to a limit; past it, the answer arrives as mail. `queen` puts it in her inbox |
| `borg settle N` | Close its own question N in the inbox, once the Queen answered it in the terminal |
| `borg reply [--to N]` | The answer to a question: question N, or the only one open |
| `borg request AREA --workspace W --name NAME` | Real work: a child directive, with a name, size, effort, workspace and assignment. Its drone works where the asker works, or in the area's first project when the area does not cover that directory or is on another machine; `--dir` names another. `--size` and `--effort` name what it runs at, `--review` asks for a drone of another vendor than the asker's, and `--harness` for one on that harness |
| `borg review [--only NAME]… TEXT` | Have the work reviewed as the directive the Queen started names, else its workflow: a request for each review, or each that `--only` names, that the drone's directive has none under way of |
| `borg mail` | Fetch what is waiting |
| `borg report` | The result to the asker, with the evidence that the request is met, or that it was called off and what is left |
| `borg plan` | Put up the plan for the Queen to accept, where the workflow of the directive she started has her accept it |
| `borg note` | Add a decision or the state of the work to the directive's record |
| `borg learn AREA --checked FILE` | Add an entry to an area, with what it was checked against: a file, or words. `--expires` names its last day. Also for the Queen, whose entry needs no `--checked` |
| `borg expire AREA ENTRY --why TEXT` | Take an entry out that no longer holds. Also for the Queen |
| `borg search WORD…` | Look for words in mail, records and transcripts; `--area` keeps to one area. Also for the Queen |
| `borg handover` | Ask for a fresh body, after writing what matters into the record. The drone's terminal closes after its last reply. `--size` and `--effort` ask for a larger model or a higher effort, for work that is above the drone's |
| `borg act commit -m MESSAGE FILE…` | Commit files of its own in a tree it shares |
| `borg act land [DIRECTIVE]` | Merge the branch of its own top directive, or of a directive it requested, into the tree that was taken from |
| `borg act push`, `borg act pr --title TITLE` | Push the branch it works on; open a pull request for it |
| `borg act run -- COMMAND LINE` | Have one command line run by the vinculum, as the Queen |
| `borg act area NAME` | Propose an area, or a change to one: `--description`, `--project`, `--grant`, `--setup`, `--teardown`, and its rules as text |
| `borg close DIRECTIVE` | Close a directive it requested: its drone ends and its worktree is removed |
| `borg hook EVENT` | Called by the harness hooks |

| For the Queen | |
|---|---|
| `borg new` | Start a directive with a drone, for an area with `--area`, in a worktree of its own with `--worktree`, with grants from `--grant`, on another machine with `--host` and `--dir`. `--dir` names where it starts, and `--cube-dir` asks for the cube's directory; "Workspaces" says where it starts otherwise. The drone runs on a model of `--size`, or on the `--model` that is named, at `--effort`, and `--harness` holds it to one harness; "Subscriptions" says what it runs on otherwise. `--name` names the directive; "Directive" says what names it otherwise. `--workflow` names the workflow it follows; "Workflow" says which it follows otherwise. `--reviews` names the reviews of its work in place of its workflow's, as "Reviews" describes. It says what the drone runs on once it has started. `--dry-run` says what the directive would start with, what its drone would run on and how its work would be reviewed, or why it would not start, and starts nothing |
| `borg ls` | Directives as a tree, with their drones, waiting mail, inbox items, grants and workflow, and the areas. `--all` includes closed directives |
| `borg handover DIRECTIVE` | Give a directive a fresh body. `--replace` closes the terminal of a drone that still runs, and `--size` and `--effort` pick the body at another size or effort |
| `borg budget DIRECTIVE` | Show a directive's budget, or change it with `--depth`, `--bodies`, `--size` and `--effort` |
| `borg subscription` | The size and effort of a drone that names none, and the subscriptions the cube uses, in its order, with their models and their state. `borg subscription NAME exhausted` says that one's quota ran out, for good or `--for` a time, and `available` that it is back; `--model` says it of one of its models |
| `borg usage [DIRECTIVE]` | The bodies that were started and how long they ran, by subscription and by directive |
| `borg record DIRECTIVE` | What happened in a directive, oldest first: what she and its asker said, the entries of its record, its inbox items and what became of each, and its drones, with why each one ended |
| `borg presence BLOCK` | Say which drone's terminal she is in; `--none` for none. Called by `borg.el` |
| `borg inbox [N]` | What needs her in every cube, or item N in full, with its diff or draft. An item of another cube than the default one is named `CUBE:N`. `--all` includes closed items; `--cube` and `--json` keep to one cube. Each cube's vinculum is started for it |
| `borg answer N…` | Her answer to item N, or `CUBE:N`: words for a question, and for a drone that waits for them; `accept` or `refuse` for an approval, or words in their place, which leave the step undone; `accept` for a result, which closes the directive, or what is missing; `accept` for a plan, which lets its drone build, or what to change. Several items named before `accept` or `refuse` get that answer each, and one that cannot be answered does not keep the others from it. `--seen SEAL` accepts one approval only while it shows the draft with that seal |
| `borg close DIRECTIVE` | Close a directive and everything requested under it. `--no-teardown` removes its worktrees without the teardown commands of their areas |
| `borg grant DIRECTIVE [GRANT…]` | Show or change a directive's grants; `--revoke` takes one back |
| `borg pin AREA ENTRY` | Pin an entry: it comes first and does not expire. `--remove` takes the pin away |
| `borg watch` | The stream of changes |
| `borg area add [DIR]` | Start a drone in a directory that proposes an area for it |
| `borg setup` | What the machine has for drones, and whether the harnesses are signed in. It writes `subscriptions.toml` in her config directory where there is none, and the workflows that are built in where there is no `workflows` directory, and checks the file, the workflows and the subscriptions her cubes use. With no cube yet, it asks whether to make one |
| `borg vinculum`, `borg cube` | The daemon and the cubes. `borg cube init` makes a cube for the current directory, with the subscriptions it uses, and starts a drone that helps set it up. `borg cube set-dir NAME DIR` sets a cube's directory, and `--none` takes it away. `borg cube edit [NAME]` opens a cube's `cube.toml`, the default cube's without a name, in her editor, `$VISUAL` or else `$EDITOR`, which holds a command line. When the editor has ended, it says what a directive that she starts from where she is would start with, as `borg new --dry-run` does, or why none would. Without an editor it is refused, and the refusal names the file |
| `borg link` | The far end of a link. The vinculum starts it on another machine |

Commands for the Queen are refused when they come from a drone's terminal.

## Workspaces

- A directive the Queen starts begins in the first of these that applies:
  1. the directory she names with `--dir`;
  2. the cube's directory, when she asks for it with `--cube-dir`;
  3. the first project of the area she names with `--area`;
  4. the project of an area that holds the directory she calls from, the deepest one when several do;
  5. the cube's directory;
  6. the directory she calls from.
- A directive that starts in a project of an area is that area's, unless she names another: its drone carries the area's name and works under its rules, grants, reach and model. A project that two areas name makes it neither's.
- It works in that directory as it is, or with `--worktree` in a new worktree taken from it.
- Each request names its workspace: a new worktree taken from the asker's branch, the asker's tree shared, or none for work that changes no code.
- The asker chooses, after reading what the area says suits the project.
- A request that names no workspace is refused.
- A worktree lies in `.borg/worktrees/<directive>` in the repository's first working tree, on the branch `borg/<directive>`, and the repository's `info/exclude` keeps `.borg/` out of its status. An area's `worktrees` names another place.
- An area's `setup` is a command line for each new worktree that is taken from one of its projects for a directive of the area, and its `teardown` one for such a worktree before it is removed. A worktree that is taken from another worktree of the project's repository, at or below the project's place there, counts as taken from the project. The vinculum runs each command with `sh -c` in the directory of the worktree that corresponds to the project, also when the drone works in a directory below it, and in the worktree's root where the project holds the whole repository or the branch has nothing in the project's directory, as the Queen and without asking her, and on another machine as the account there. What a command printed and how it ended goes into the directive's record. A `setup` that does not end is stopped after half an hour, and a `teardown` after one minute.
  - `setup` runs on its own, and the drone starts without waiting for it. The brief tells a drone that reads it meanwhile to wait, and mail tells that drone how the command ended. A command that failed leaves the worktree and the drone, which has the output in its mail or its brief.
  - `teardown` runs when `borg close` has ended the directive's drones. When it fails, the close stops there and is refused with what it printed. That directive's drones have ended and its worktree stays, the directives the close took before it are closed, and the rest are as they were. `borg close --no-teardown` removes the worktrees without it, and is the Queen's.
- A report from a worktree is refused while work there is not committed.
- In its own worktree a drone commits freely with plain git. When a child is delivered, its asker merges it inside its own worktree. The lasting step is a branch landing in a tree the Queen works in: `borg act land`. That is also how a branch lands that was not taken from the asker's worktree, such as one in an area's project on another machine.
- In a shared tree, and in the Queen's own, the commit is the lasting step. A drone commits its own files through `borg act commit`. With the grant `commit` the vinculum commits at once. Without it the changes stay uncommitted, the diff goes to the inbox, and the vinculum commits when she accepts.
- `borg close` ends a directive's drones and removes its worktrees and their branches, with everything requested under it. It is refused while a request under it is open, an approval waits, a `setup` still runs, or a worktree holds work that has not landed where it was taken from: files that are not committed, untracked ones included, or commits that are not merged there.
- The brief for a shared tree says: own files and own hunks only, and one named owner for each shared thing, such as a schema push or the dev server.

## Authority

Every drone runs as the Queen's own user account.
The limits below guard against mistakes and overreach: a drone that follows its instructions cannot do the action by the normal route and has to ask.
They do not hold against a drone that works to get around them; that takes isolation, which is listed under Later.

- **The vinculum acts; the drone asks.** Without a grant, `borg act` becomes an inbox item showing the exact diff or draft, which the vinculum computes itself. With a grant, the vinculum performs the action at once. Every action is logged in the directive's record.
- **Five actions:** commit in a shared tree, land a branch, push, open a pull request, and run one exact command line.
- **What she accepts is what happens.** The vinculum computes the draft again before it acts. When that differs from what she was shown, nothing is done, the item shows the new draft, and she answers again. It commits the files as the draft read them, and merges or pushes the commit the draft named. An item in full carries a seal of its draft; an accept that names a seal is refused when the item shows another draft by then.
- **Her own work in progress is left alone.** Nothing is committed or landed in a tree where a merge, a rebase, a cherry-pick or a revert is under way.
- **A grant** sits on a directive she started, where it holds for everything requested under it, or stands in an area's rules, where it holds for that area's drones. It says what the vinculum may do on a drone's request without asking the Queen: `commit`, `land`, `push`, `pr`, or `run:` with one exact command line. A `run:` grant holds in the drone's workspace and its area's projects; elsewhere the command waits for her.
- **The pre-tool hook** marks a session that reads outside content and refuses a short list: `--no-verify` and a hooks path given on git's command line, and `gh` commands that write. While a plan waits for the Queen, it also refuses the tools that edit files where the work is, as "Plan" describes.
- **A marked session holds no grants.** Its requests always reach the Queen, and the item says what the session had read.
- **The result** of a directive she started waits in the inbox. Accepting it closes the directive, and with it the questions of the directive that are still open; her words send it back to the drone. So do her words to the drone after its report, in its terminal or as the answer to one of its questions or, in place of a verdict, to one of its steps: the directive is open again, its record says why, and the drone is told to report again when it is done, also where its report still stands.
- **Budgets hold by construction,** because the vinculum starts every body. The default is depth 5, twenty bodies at once per top directive, and no size or effort above the top drone's. The reviews a workflow or a directive names are bounded by none of the depth, the size and the effort, as "Reviews" describes. A body counts while its directive is open, and while it answers a question. `cube.toml` sets the budget under `[budget]`, with `depth`, `bodies`, `size` and `effort`, and the Queen changes it per directive with `borg budget`. A top directive whose model was named outright counts as the size of a directive that names none.
- **A question** a drone asked is closed by that drone once the Queen answers it in conversation. **An approval** is closed only by her, through the inbox.

Two limits can be made real without isolation, each optional: a read-only account on a machine, named in the area's rules, and a read-only GitHub token for drones.

## The Queen's clients

### borg.el

- Every call is asynchronous. The vinculum never calls `emacsclient`.
- **`borg-mode`:** reads the cubes from `borg cube ls --json` and follows each with one `borg watch --json` process, which starts that cube's vinculum when it does not run; while the mode is on, a vinculum that was stopped starts again within 15 seconds. Events lead to a new reading of `borg ls --json` and `borg inbox --json`, one reading of a cube at a time. `borg-inbox`, `borg-overview` and `borg-new` turn it on.
- **Inbox buffer:** sections by cube, then directive. An item expands in place to the question, the options, the recommendation, what waits on it, and the draft. What it says is shown as Markdown with the markup hidden and code blocks in the colours of their language, by `markdown-ts-view-mode` where Emacs has that mode and its grammars, and as it was written elsewhere. Keys answer, approve, refuse with a comment, show the diff, or jump to the drone. Her words are written in a buffer of their own for each item and kind of answer, as for a directive, and stay there where borg answers with an error; an accept with a comment goes from that buffer without a question. A step is approved only while the buffer shows what it would do, and the accept names that draft by its seal; for an accept with a comment, that is the draft shown when its buffer was last opened. On the heading of a directive or a cube, the accept key first opens the steps under it that do not show it, and pressed again accepts them all after one question that names them, each by its own seal. With a region it does so for the steps the region touches, and `A` for every step in the inbox. Where the inbox changes so that the region would touch another step, the region is no longer active.
- **A diff in the inbox:** the draft of a step in git has a section for each commit, and one for each file of its diff, whose heading says what became of the file, with its mode where that changes, and how many lines are added and removed. A file opens to its hunks. The files of a diff of up to 100 lines are open from the start. The draft of a command line or of an area is shown as it is.
  - The key for the diff shows the range of a landing, a push or a pull request in magit, and for a commit in a shared tree the magit status of that tree. `RET` on a file does the same and goes to the file, or says that magit does not list it, and on a commit shows the commit. The repository, its machine and the range come with the item in full, from `borg inbox N --json`.
  - Where the draft has no diff, the repository is on another machine, or Emacs has no magit, the draft is shown in `diff-mode`.
  - A step is approved with its files closed or open: the seal stands for the whole draft.
- Her words reach `borg answer` and `borg new` on standard input, so none of them is taken for a verdict or an option.
- **Overview buffer:** directives with their drones (status, area, model) and the machine of those that are on another one, and the areas. From here she jumps into a terminal, starts a directive, or closes one as `borg close` does, with `--no-teardown` under a prefix argument; the close key works on a directive in the inbox too.
- **Record buffer:** what `borg record --json` prints of one directive, an entry to a section, with its words and its record as Markdown. A key in the inbox and the overview opens it for the directive at point, and the jump to a drone does where the directive has no drone. It is read again on each change while a window shows it, and its close key closes the directive.
- **Mode line:** the quiet count. A parked directive raises a notification through `alert`: a question, a step to approve, a plan or a drone that waits for her words, that arrives after the inbox was first read.
- **The jump to a drone** goes by the Rex session and block that `borg ls --json` and `borg new --json` print. `borg-show-block-function` shows the terminal; by default rexel does, and attaches to the session first when Emacs is not attached to it. For a drone on another machine rexel connects to the Rex server it knows by the machine's name.
- **Starting a directive:** `borg-new` is a transient with the options of `borg new`; with a machine named, the directory is read as text. Her words are written in a buffer of their own, in `markdown-ts-mode` where Emacs has that mode and its grammars, and in `text-mode` elsewhere. Its header says in one line what `borg new --dry-run` says of the menu's options, or why the directive would not start: what the drone would run on, the reviews in the way a workflow names them, each with the size, or the model in its place, and the effort its drone would be picked by, the workflow, where the directive would start, its area and its grants. It names no keys. `C-c C-o` in the buffer shows the menu again with those options, and `c` there comes back to her words. The drone's terminal is shown once it has started.
  - Called from a project of an area of the default cube, the menu starts with that project and area.
  - Elsewhere it starts empty when that cube has a directory, and the directive starts there. For a cube without one it starts with the current project or directory.
  - With a prefix argument it asks for the cube's directory, wherever she is.
  - The menu's heading over size, effort, harness and model says what a directive runs on that names none of them, from the `start` of the cube's listing. Sizes, efforts, harnesses and workflows are completed.
- **An area for a directory:** `borg-area-add` reads a directory, the current project unless she names another, and calls `borg area add` for it. With a prefix argument it reads the cube as well.
- **Settings:** `borg-config` visits the `cube.toml` of the default cube. With a prefix argument it reads which settings to visit, of the files there are, each shown with its place: the `cube.toml` of a cube, `subscriptions.toml`, a workflow, or the `area.md` of an area. It takes the homes of the cubes and her config directory from `borg cube ls --json`. Each time such a buffer is saved, the echo area says in one line what `borg new --dry-run` says, or why no directive would start: for the cube of a `cube.toml`, for the workflow of a workflow's file, for the area of an `area.md`, and for the default cube where the file names none.
- **Presence:** `borg-presence-mode` tells the vinculum which drone's terminal is selected: on each change of window, buffer or focus, and every 30 seconds while it stays the same. After five minutes without input she counts as away.
- **Other packages:** `borg-changed-hook` runs when what Emacs knows of the cubes changes. `borg-directives` and `borg-items` return the open directives and the inbox items, each with its cube as the sections of the buffers have them, so that the commands work in sections derived from these. `borg-errors` returns why a cube did not answer, and `borg-cube-name` its name. `borg-insert-item-body` inserts what an item says as the inbox shows it, into the section that is being inserted, whose keymap the sections of a draft use.
- A draft is approved or refused with a comment, or answered in words, never edited in place.

### Shell

`borg inbox` and `borg answer` work in any shell that is not a drone's terminal, and cover every cube.
On the phone that is a shell tab in the Rex app.

## Tests

- **Go unit tests** for the store, the home, the policy and the git hooks.
- **Tests of the vinculum** against a fake Rex and real git repositories, and of the binary with real git under a drone's environment.
- **A fake harness:** a small program that behaves like a harness in a Rex tab. It takes a prompt, runs `borg` commands, reports status and calls the hooks. Delivery, wake and clones are tested against it in real Rex tabs, without spending tokens: `make delivery ROUNDS=100`.
- **Drones on another machine** are tested with a second Rex server on the same machine, which has a home directory of its own: `make reach`. The vinculum's own tests stand in for such a server and run the far end of the link in the test.
- **ERT tests** for `borg.el`, run by `make test` in a batch Emacs.
- **A short manual check** for each real adapter.

## Stages

Each stage ends in something usable.
Stages 0 to 7 are built with the existing skills.
Borg runs its own builders from then on, when the Queen is there to answer its inbox.

### 0. Spike

**State:** done. The scripts are in `spike/`, and the results are in the table under "The four harnesses".

A throwaway script stands in for `borg`. No Go.
Each harness is checked for:

1. Start as a tab without focus, in a given directory, with a given model, a first prompt and no connectors.
2. The environment reaches the shell tool: `REX_BLOCK`, the socket path and the git settings.
3. Status: reported to Rex, or available from a hook.
4. The end-of-turn hook can hand over text so the turn continues.
5. The prompt hook sees the submitted text and can add to it.
6. The pre-tool hook can refuse a call while permission prompts are off.
7. A hook at session start and after a compact can add text.
8. Wake: one pasted line and Enter start a turn in an idle session, twenty times in a row.
9. Clone: a second session starts from the first one's conversation.
10. Hooks can be given for one session, or only through the config directory.
11. Where the session id and the transcript are.

A failed check gets a fallback, not a redesign:

| Missing | Fallback |
|---|---|
| End-of-turn hook | Mail waits until the drone is idle, then the wake |
| Prompt hook | The drone reports the Queen's words itself, marked as retold |
| Pre-tool hook | The session counts as having read outside content |
| Clone | A fresh body from the record |
| Hooks for one session | Hooks in the config directory |

**Done when** the table under "The four harnesses" holds observed results for all four, and Claude Code, agy and pi pass checks 1, 2, 3 and 8.

### 1. One drone

**State:** done.

The Go binary, the vinculum, a cube home in git, SQLite.
`borg new`, `borg brief`, `borg note`, `borg handover`, `borg ls`, the hooks, the Queen's words recorded.
Claude Code only.

**Done when** a directive started with `borg new` has its record in the cube's home with the Queen's words verbatim; a fresh body carries on from the record after the first drone's tab is closed; and restarting the vinculum loses nothing.

### 2. Many drones

**State:** done.

`borg request` with the workspace choice, `borg ask`, `borg report`, `borg mail`, the three-way delivery, budgets, clones.
Areas as addresses: `area.md` written by hand, no entries.
Presence from a first small `borg.el`.
agy as the second adapter.
The fake harness and its delivery tests.

**Done when** one drone, given a task that spans two areas, requests work from both, receives both results and reports, without the Queen touching a sub-drone; the same run passes with an agy sub-drone; nothing is ever typed into the terminal the Queen is in; and the delivery tests pass a hundred runs in a row.

This stage replaces the orchestrate skill.

### 3. Authority and inbox

**State:** done.

Inbox items, `borg inbox`, `borg answer`, `borg settle`.
The git hooks, the pre-tool hook, the refuse list, marking.
`borg act` with the five actions, `borg grant`, the commit setting.
Finishing a directive: delivered, `borg close`, teardown.

**Done when** a drone's `git push` is refused in its own shell; under "the Queen checks first" a commit or landing shows its exact diff in the inbox and happens only after her answer; under a grant it happens at once and is logged; `borg answer` from a drone's terminal is refused; a closed directive leaves no drones and no worktrees; and a directive with work that has not landed is not torn down.

### 4. Emacs

The inbox and overview buffers, the mode line, notifications, the jump to a drone, starting a directive.

**Done when** the Queen answers an item, checks a diff, jumps to a drone and starts a directive from Emacs, and Emacs never waits on the vinculum.

**State:** done.

### 5. Memory

`borg learn`, entries, the staleness check, the size cap and consolidation, proposed areas, each area's reach, search over transcripts and messages.

**Done when** a drone's entry is there for the next drone that reads the area; an entry whose cited file changed shows as unverified; an area over its cap is consolidated by one body; a proposed area reaches the inbox; and an area's rules change what its drones can reach.

**State:** done.

### 6. Sizes

`subscriptions.toml`, sizes and efforts, a body picked by size and vendor, usage per subscription and directive, switching vendor.
The pi and Codex adapters.
Review by another vendor by default.

**Done when** a request for a size gets a body from the list; with one subscription marked exhausted the next body comes from another vendor at the same size; with none left the directive parks; and a review goes to a vendor other than the builder's.

**State:** done.

### 7. Reach

Remote drones: the vinculum's socket forwarded with `rex forward new -R`, the binary copied with `rex cp`, worktrees on the remote machine.
Several cubes side by side, shown together in the inbox.

**Done when** a drone on a second machine fetches its brief through the forwarded socket and completes a request; and two cubes run at once, each drone reaching only its own, with both in one inbox.

**State:** done, with a second Rex server on the Queen's machine as the second machine.

## Later

- **Isolation:** a sandbox, a separate user account, or a machine without credentials, for drones that read outside content.
- **Standing directives.**
- **Web and mobile clients.**

## Open

- Switching connectors off on Codex and agy, and plugin tools on Claude Code.
- A wake typed into a terminal the Queen has left submits a line she left half-typed there.
- A worktree inside the repository finds the main checkout's untracked files above it, such as installed dependencies.
- A worktree outside its repository starts without what direnv loads in the main checkout, and so does every worktree of a repository that tracks its `.envrc`: direnv allows a file by its path. Where a worktree loads the main checkout's `.envrc`, the paths that file sets lie in the main checkout.
- An area's `setup` and `teardown` run in the vinculum's environment: that of the shell that started it, with what direnv had loaded there, and not what direnv loads for the worktree.
- An area's `setup` and `teardown` run what the worktree's branch holds, such as a build file that a drone changed, as the Queen: without the git hooks, with what the area's reach takes from its drones, and also for a worktree that a marked session asked for.
- A `setup` that still runs when the vinculum stops is not recorded, a drone that waits for it is not told, and a close does not wait for it.
- A `teardown` holds up every other start, hand over and close in the cube while it runs.
- A drone changes the machine outside its workspace when its task seems to need it, such as installing a package to run tests.
- Codex started with `-c` overrides runs without its shared background server. Whether `codex queue` reaches such a session is untested.
- How usage is read from each harness. `borg usage` counts bodies and the time they ran, not tokens.
- The vinculum sees by itself that a quota ran out only of a Claude Code drone on the Queen's machine. For Codex, pi and agy, and for a drone on another machine, the Queen marks the subscription or its model, and hands over the directives whose drones run on it.
- The vinculum finds that the quota ran out only at the end of a turn that failed on it, from what Claude Code writes to its transcript, which is not a documented interface.
- After the vinculum restarts, the error of a drone that waits for a body because its quota ran out is told to whoever the drone answers to.
- Drones propose changes to which model is of which size in words, to the Queen. Nothing records how a model did.
- The models of each size are built into borg and age with the vendors' releases. A subscription's `models` names newer ones until borg is built again.
- A mark on a subscription as exhausted is kept per cube, also where several cubes spend the subscription.
- An area names no size or effort of its own. Its drones run at what the request names.
- A namer speaks the requests of Anthropic's Messages API alone, and sends its key as `x-api-key`. Amazon Bedrock takes that with a Bedrock API key and not with the credentials of a role, and an API that takes other requests, such as OpenAI's, cannot name directives.
- The words of a directive go to the namer's API whole, whatever harness and vendor the directive's drone runs on.
- With a model named outright that lacks the effort, a Codex or agy drone does not start. The Queen names a lower effort, for a review in its workflow.
- Mail for a drone whose harness reported an error waits until someone prompts the drone: the vinculum wakes a drone only at rest.
- When the terminal of the drone of a requested directive is gone, its asker is not told, and waits for a report that does not come.
- A drone that works on what its asker found missing after its report holds a delivered directive: it does not count in the budget, and `borg ls` and its asker's brief show its request as delivered.
- A model named without a harness runs on the first subscription's harness at each start. After the order of the list changes, that may be a harness that does not have the model.
- A named model that no subscription of its harness has for a size spends the first of them, and a review of its work avoids that one's vendor, which may not be the model's.
- An area that names only a model runs it on its asker's harness, which in a cube with several vendors may be one that does not have that model.
- A subscription without a config directory uses what the harness finds in the Queen's own environment.
- agy has no config directory that can be set, so a cube has one agy account.
- What Codex and pi report for tools other than the shell was not observed. A session there is marked for outside content by its shell commands, and by tool names that hold `web`, `url`, `browser` or `http`.
- Marking a session that fetches outside content through a shell command depends on recognising the command, and is incomplete.
- A report or an answer from a marked session does not mark the session that reads it.
- `borg-show-block` attaches to a Rex session through functions that are internal to rexel. rexel has no public function that shows a block by its session and block ID.
- The git hooks rest on the drone's environment. A program that drops that environment, or a repository outside the drone's directory and its area's projects, is not covered.
- The vinculum commits, merges and pushes as the Queen, so her signing key and her credentials must work without a prompt.
- An action that still runs when the vinculum stops is not recorded, and its approval stays open.
- A directive the Queen started closes only on her word. Nothing checks that a drone had the optional reviews of its workflow, or said in its report why it left one out.
- The reviews the Queen names for a directive stay as they are once it has started. Where one that is not optional cannot be had with the cube's subscriptions as they are, its lasting steps wait.
- The reviews a workflow names hold back a lasting step once each has reported since the plan was accepted, whatever it covered: a review of an earlier state of the work counts as well. Commits with plain git in a worktree of the drone's own do not wait for them.
- A drone is told to enter what it learned before it reports. Nothing checks that it did.
- While a plan waits for the Queen, writes from the shell, commits with plain git in a worktree of the drone's own and the tools of Codex and agy are not refused: the drone is only told not to build.
- A directive keeps the workflow it started with.
- A file that `borg setup` wrote for a workflow that is built in says what borg said when it was written.
- A drone rests, for the item that says it waits for the Queen's words, after the hook at the end of a turn. Claude Code runs none when she interrupts a turn, and the drone then counts as working until its next turn ends.
- The vinculum does not know what Codex and pi run in the background. A drone on one of them that has such work rests at the end of its turn, and the item that says a drone waits for the Queen's words comes though the drone may go on by itself when the work reports back.
- A question that a drone asks in its reply while its harness runs something in the background reaches her inbox when that has ended and the drone's next turn is over, or after ten minutes.
- A body that answers a question and ends its turn to wait for work of its harness in the background is reminded once, then answered for and ended.
- A message to a Claude Code drone from another of her sessions, from an agent team or from a channel is recorded as her words.
- A bare `/loop` in a Claude Code drone, which its harness expands only when it fires, is recorded as her words each time it fires.
- Where the vinculum does not know that the Queen is in a Claude Code drone's terminal, as with `borg-presence-mode` off, what she types there that is the same as a prompt its harness has scheduled is taken as the harness's.
- A prompt that a Claude Code drone's harness has scheduled and that fires while the Queen is in its terminal is recorded as her words.
- What a drone's harness has scheduled, and what it runs in the background, is known from the end of its last turn, and not after the vinculum starts again until the next one.
- The item that says a drone waits for the Queen's words can come for a moment while mail is on its way to the drone, after her answer to another item of its directive and after the report of a request; the wake for the mail takes it away. It can also come while she hands a request over with `borg handover --replace`, between the end of its drone and the start of the fresh one, whose first prompt takes it away.
- With `borg-presence-mode` off, the vinculum does not know that she is in a drone's terminal, and its item comes at the end of each turn of a conversation with it.
- What a drone says in its terminal is in its harness's transcript alone. The record holds the Queen's side of a conversation, and a fresh body reads of the drone's side what it noted.
- Work that is to be thrown away is removed by hand, with git, before `borg close` goes through.
- A pull request is opened in the repository the branch's remote names, not in the one it was forked from.
- `borg ls` reads every directive, closed ones too.
- A drone's identity rests on `REX_BLOCK`, which a drone could falsify, and on the block IDs of all Rex servers being different from each other.
- An entry without code names what it was checked against in words, and nothing verifies those.
- The staleness check compares with the main checkout of the file's repository. An entry checked in a worktree shows as unverified until its branch lands there.
- An area's `ssh = false` and `github = false` cover the agent and the token. An SSH key that needs no agent, and git's own credential helper, still work.
- Named identities for an area's drones, such as a deploy key of their own.
- An area's reach, machine, harness, model, workflow, worktree directory and cap are the Queen's to write in `area.md`. A drone proposes the rest.
- An accepted change to an area writes its header anew, so comments in the header are lost.
- A drone at work learns of a new or changed area with its next brief.
- In Emacs the area of a new directive is looked up among the default cube's areas, also when another cube is chosen in the menu.
- `borg cube init` finds a harness by its name on `PATH` and does not ask whether it is signed in. `borg setup` asks, and agy has no command that says.
- `borg setup` asks a harness about the models of the subscription. pi with a vendor's models under other names than the ones above shows as not signed in for them.
- pi lists the models of a provider whose sign-in has run out, so `borg setup` takes it for signed in.
- `borg setup` takes a harness for signed out when its command exits with another status than 0. A harness too old to have the command shows as signed out.
- `borg setup` lists each harness with its own account. A second account, a cube's own list and reach are written by hand, and so is every change to a file that exists.
- The drone that guides a new cube sets up areas.
- The size a consolidation left an area at is not stored. After the vinculum restarts, an area that stayed over its cap is consolidated again with a drone's next entry.
- `borg search` reads the transcripts on every call, for up to 20 seconds. It reads the file a drone's harness named as its transcript, wherever that is.
- Entries of one day are shown in the order of their names, not of their time.
- The vinculum runs `git status` and `git diff` in the repository of a cited file, with the file monitor off and without locks. A repository's own configuration can still name programs that git runs there, such as a filter.
- A link was run between two Rex servers on one machine. Two machines, and two platforms, are untested.
- A directive on a machine that is gone for good cannot be closed, and its drones stay listed.
- `borg search` does not read the transcripts of drones on other machines.
- A subscription is taken to be signed in on every machine its drones run on.
- On another machine, every process of the account reaches the vinculum through the forwarded socket.
- A lasting step on another machine runs as the account there, with that machine's git settings, signing key and credentials.
- `borg inbox --json` shows one cube.
- A machine has one name. Under two names it gets two links, which take the forwarded socket from each other. So do two Queens' machines that have a cube of the same name and drones on one machine.
- A git call of the vinculum is stopped after 10 minutes.
- An area that names a machine and no project is consolidated on the machine of the drone whose entry took it over its cap.
- `borg-show-block` finds the Rex server of another machine by the name the directive has for it, which rexel must know as a host.
