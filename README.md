# Borg

Borg lets one person work through many coding-agent sessions at once.

You are the Queen. You give a directive to a drone: a Claude Code, Codex, pi or Antigravity (`agy`) session in a Rex terminal. The drone plans and decides, and hands the building to other drones, by area: they work at once and report back to it. What needs you waits in one inbox: questions, plans, lasting steps to approve, and results.

[VISION.md](VISION.md) says what borg is for. [PLAN.md](PLAN.md) says how it is built, describes every command and file, and lists under "Open" what does not work yet.

## Requirements

- Go 1.27 to build.
- `rex` and `git` on your `PATH`, and a Rex server.
- One harness or more, signed in: `claude`, `codex`, `pi` or `agy`.
- For the Emacs client: Emacs 29.1, magit-section, transient, alert and rexel, and magit to look at commits and diffs in it.

## Install

```sh
make install    # go install ./cmd/borg
```

`make build` writes `bin/borg` instead.

## Setting up

```sh
cd ~/src
borg setup
```

`borg setup` looks at what this machine has for drones: Rex, git, and which of the harnesses are installed and signed in. Then it asks three things, each with an answer that Enter takes, and writes the answers to `~/.config/borg/subscriptions.toml`:

- the harnesses your drones run in, the preferred one first: those that are installed and not signed out;
- the size and effort of a directive you start: `l high`;
- the size and effort of a drone that a drone asks for: `l high`, or the directive's where that is lower.

"Models" below says what a size and an effort are. pi runs the models of several vendors, so it is asked about first, and is listed only with the vendors you name for it, the preferred one first. With several it is listed once for each, as `pi-openai` and so on. `--yes` takes the answers without asking. The file defines your accounts, and holds a commented-out `use` line that names them all.

When you have no cube and nothing is missing, it asks whether to make one, and goes on as `borg cube init` does below.

It also writes the two workflows that are built in to `~/.config/borg/workflows/`, where there is no such directory; "Workflows" below says what they are.

Once the file is there, `borg setup` leaves it as it is and checks it against the machine: each subscription's harness, its config directory and its sign-in, also those that your cubes use. It fails when one of these is missing for a subscription that drones use, or Rex or git is. For a harness that is installed, not signed out and not listed it shows the lines to add. agy has no command that says whether it is signed in.

## A first cube

A cube is one independent set of directives, areas and drones. The first cube you make is the default one.

```sh
cd ~/src
borg cube init
```

`borg cube init` checks that Rex, git and a harness are there, and says what is missing. Then it asks four things, each with an answer that Enter takes:

- the directory the cube's drones start in: the one you are in;
- the cube's name: that directory's name, `src` here;
- the directory for the cube's records, its home, which borg keeps: `~/.local/share/borg/src`;
- the accounts its drones run on, in the order they are tried: those that `~/.config/borg/subscriptions.toml` uses.

It writes the answer to the last into `cube.toml` in the cube's home, as a line `use = [...]`. Where it is the default, the line is commented out, and the cube follows `~/.config/borg/subscriptions.toml` as you change it. The file shows every other setting a cube can make as well, commented out and explained, each with a value it can take, mostly the one it has when the cube is made.

It makes the cube and starts a drone in that directory which helps you set it up: it looks at what is there, asks which projects become areas, and proposes them. Its terminal opens as a tab in the Rex session you are in, or in the session `borg-src` when you are in none.

`--yes` takes the answers without asking, `--dir`, `--home` and `--use` name them, and `--no-guide` starts no drone. `borg cube add NAME HOME [--dir DIR]` makes a cube without any of this, or registers a home that exists.

## A first directive

```sh
cd ~/src/project
borg new --dir . "Find out why the login test is flaky."
```

`borg new` starts a drone. Its terminal opens as a tab in the Rex session you are in, or in the cube's session when you are in none. You talk to the drone there. With `--worktree` it works in a git worktree of its own.

Where it starts:

1. in the directory you name with `--dir`;
2. else in the first project of the area you name with `--area`;
3. else, when you are inside a project of an area, in that project;
4. else in the cube's directory, `~/src` above, which `borg cube set-dir src DIR` changes;
5. else where you are.

`--cube-dir` asks for the cube's directory wherever you are. A directive that starts in a project of an area is that area's.

```sh
borg ls                 # the directives, their drones, and the areas
borg inbox              # what needs you, in all your cubes
borg inbox 1            # one item in full, with its diff or draft
borg answer 1 accept    # or refuse, or your words
borg answer 2 3 accept  # several at once
borg close DIRECTIVE    # end its drones and remove its worktrees
borg record DIRECTIVE   # what happened in it, oldest first
```

`borg help` lists every command.

Each cube has a daemon, the vinculum. It starts with the first `borg` command for the cube; `borg vinculum status` and `borg vinculum stop` look at it and stop it.

Claude Code asks whether it trusts a repository it has not seen. Such a drone shows as blocked until you answer in its terminal.

A drone whose harness reports an error, such as on a model that your account does not offer, waits in your inbox as well. When another drone asked for its work, that drone is told instead.

Accepting a drone's report closes its directive, and with it the questions that the drone asked you and that are still open: a question that the report settles needs no answer. A step that waits for your approval is answered first. When you speak to the drone after its report, in its terminal or by answering one of its questions or steps in words, the report leaves your inbox, and the drone is told to report again when it is done. When no drone works any more on an open directive that you started, such as after the terminal of its drone was closed, your inbox says so: `borg close DIRECTIVE` closes the directive, and `borg handover DIRECTIVE` gives it a fresh drone.

## Workflows

A workflow says how the drone of a directive you start works with you. Two are built in:

- `talk`, which a directive follows unless you say otherwise: the drone reads what your request touches, tells you what it found and what it recommends, and asks what is yours to decide. It asks in its reply, in its terminal, and you talk there. When you agree, it puts up the plan, and builds once you accept it.
- `auto`: the drone goes ahead without waiting for your word. What only you can settle, it puts in your inbox as a question of its own, and goes on meanwhile with the rest.

A drone of yours that ends its turn and has nothing under way, no open request that a drone works on, no question to another drone, no work in the background and nothing else in your inbox, waits for your words. Your inbox says so, as an item of the kind `turn`. Work in the background, such as a test run, holds the item back for ten minutes at most, so that a server that stays up does not keep a question from you. While you are in its terminal, or that of a drone it asked for work, no new one comes, and one that is there stays. Where a drone it asked for work rests without a report, the item names that request. You answer there, or with `borg answer N WORDS`, and the item goes when the drone, or the drone of its request, works again.

A drone puts up its plan with `borg plan`, and it waits in your inbox as an item of the kind `plan`. Until you accept it with `borg answer N accept`, or `a` in Emacs, the vinculum refuses the drone's lasting steps, requests of work that changes files, and the tools of Claude Code and pi that edit files in the project. Proposing an area still goes. Saying "go" in its terminal is not accepting. Your words in place of an accept go to the drone, and it puts the plan up again. When the plan changes later, the drone puts the new one up, and building waits again until you accept that.

A directive follows the first of these that names a workflow:

1. `borg new --workflow NAME`;
2. the header of its area, `workflow = "auto"` in `area.md`;
3. the cube's `cube.toml`, with the same line;
4. `~/.config/borg/subscriptions.toml`, with the same line;
5. `talk`.

A workflow is a file in `~/.config/borg/workflows/`, and one of your own is a file `NAME.md` beside the two that `borg setup` wrote. A file named `talk.md` or `auto.md` takes the place of the one that is built in:

```markdown
+++
questions = "reply"    # the drone asks in its reply; "inbox" for an item in your inbox
plan = true            # it builds once you accept its plan
reviews = ["other", "claude?:xl"]  # the reviews before a commit, a landing, a push or a pull request
+++
Talk the work through with me before you build.
```

The text below the header is told to the drone as it stands, and is read again for each brief, so a change reaches a drone that runs with its next `borg brief`. Whether a directive waits for its plan is set when it starts.

`reviews` names the reviews the work has before it lasts: `other` for a drone of another vendor than the one that built it, one of your subscriptions such as `claude2`, or a harness such as `claude` or `codex`. A name is the subscription where the cube uses one of that name, else the harness, and a subscription gives the review from that account alone, so the reviews can spend another account's quota than the build. Each can have `:SIZE` for a size of model, `:EFFORT` for an effort, or both in that order, as in `claude:xl:max`. The drone asks for them with `borg review`, each reviewer reports to it, and it fixes what they find. A commit, a landing, a push or a pull request is refused until each review has reported since you accepted the plan, or since the directive started where it has no plan. The size and effort a review names are not bounded by the budget.

A `?` after who reviews makes a review optional, as in `claude?:xl`. The drone is told to have it by default and to leave it out only for a small change or in a later round, such as after fixing what a first review found, and to say so in its report. Nothing waits for it, and where it cannot be had, such as when the other vendor is out of quota, the drone leaves it out instead of asking you. Both built-in workflows name `reviews = ["other?"]`, which is left out where the cube uses no subscription of another vendor than the drone's. `reviews = []` means no review: the drone is not told to have one.

Which accounts review differs from cube to cube, so a cube's `cube.toml` can name the reviews of a workflow in its place, one list for each workflow:

```toml
[reviews]
talk = ["claude-work"]
auto = ["claude-work?"]
```

A workflow the table does not name keeps the reviews of its file, and a review there may name only a subscription that the cube's `use` names. `borg setup` checks that each workflow the table names is there. A review in a workflow's file on a subscription the cube does not use is left out where it is optional, and otherwise the drone asks you to change it.

`borg new --reviews` names the reviews of one directive in place of its workflow's, with commas between them:

```sh
borg new --reviews 'other?,claude:xl:max'   # by claude at the size xl and the effort max, and by default by another vendor
borg new --reviews none                     # no reviews
```

They stay as they are once the directive has started.

The wait for your accept holds for what goes through borg and for those tools. Writes from the shell, commits in a worktree of the drone's own, and the tools of Codex and agy are only told to wait.

## Areas

An area is a part of your work that drones address by name, such as a project or a service. `borg area add` in a project starts a drone there that looks at it and proposes its area. You can also ask a drone you talk to: "add an area for every project in ~/src". A proposal waits in your inbox with the exact file, and is written when you accept. An area is changed the same way, and you are shown the diff.

The file is `areas/NAME/area.md` in the cube's home:

```markdown
+++
description = "The API server"
projects = ["/Users/you/src/api"]
grants = ["commit"]
+++

Run one migration at a time.
```

The text below the header is for the drones that work there. A drone hands work to an area with `borg request` and asks it a question with `borg ask`. What drones learn about an area they add with `borg learn`, and `borg area NAME` shows it.

A worktree holds only what git tracks. The header can name two command lines for the worktrees that the area's drones get of its projects:

```toml
setup = "make deps"                # run in each new worktree, before its drone works there
teardown = "make services-down"    # run in a worktree before `borg close` removes it
```

Both run as you, without asking, in the directory of the worktree that corresponds to the project. What `setup` printed goes into the directive's record, where the drone reads it, also when it failed. When `teardown` fails, or has not ended after one minute, `borg close` is refused with what it printed and the worktree stays, with its drones ended; `borg close --no-teardown DIRECTIVE` removes it without the command.

With areas for your projects, a drone started in the cube's directory is one to talk to about all of them: "check the latest run of the batch and say what is wrong" goes to the area that holds the batch.

## Models

A drone runs on a model of a size, at an effort. The efforts are `low`, `medium`, `high`, `xhigh` and `max`, and the sizes are:

|Size|Claude Code|Codex        |agy              |
|----|-----------|-------------|-----------------|
|`xl`|fable      |gpt-6.2-astra|gemini-4-carbon  |
|`l` |opus       |gpt-6.2-sol  |gemini-4-neon    |
|`m` |sonnet     |gpt-6.1-terra|gemini-4-neon    |
|`s` |haiku      |gpt-6-luna   |gemini-4-hydrogen|

```sh
borg new --size xl --effort xhigh "…"   # the largest model
borg new --harness codex "…"            # Codex, at the size and effort of any directive of yours
borg new --model sonnet "…"             # one model, by its name
borg new --size xl --dry-run            # what it would run on, and nothing starts
```

`borg new` says what the drone runs on once it has started, and `--dry-run` what it would run on, where the directive would start, and its area, workflow, reviews and grants, or why it would not start.

A directive that names none of this runs on Claude Code's opus at `high`, and so does a drone that a drone asks for. `~/.config/borg/subscriptions.toml` says otherwise, and defines your accounts. `borg setup` writes it, and you change it by hand:

```toml
size = "xl"                   # a directive you start
effort = "xhigh"
use = ["max"]                 # the accounts drones run on, in the order they are tried; all without it

[request]                     # a drone that a drone asks for
size = "l"
effort = "high"

[[subscription]]
name = "max"
harness = "claude"

[[subscription]]
name = "work"
harness = "claude"
config = "~/.claude-work"     # Claude Code's config directory for this account
models = { xl = "opus" }      # this account's largest model
```

Your accounts are defined in `~/.config/borg/subscriptions.toml` only, and an account that `use` leaves out is defined and not used, like `work` above. A cube's `cube.toml`, in its home, can hold the other settings of that file for the cube, and borg takes what it leaves open from `~/.config/borg/subscriptions.toml`. A cube that spends other accounts names them there with `use`, which `borg cube init` writes:

```toml
name = "work"
dir = "/Users/me/work"
use = ["work", "max"]         # the accounts of this cube, in the order they are tried
effort = "high"
```

These settings stand above the file's first `[...]` line: below `[budget]`, `effort` would be read as the budget's. Both files are read anew for each drone.

`borg cube edit` opens the default cube's `cube.toml` in your editor, `$VISUAL` or else `$EDITOR`, and `borg cube edit NAME` that of another cube. When the editor has ended, it says what a directive that you start from where you are would start with, as `borg new --dry-run` does, or why none would.

An account on Amazon Bedrock is a config directory whose `settings.json` sets Claude Code's Bedrock variables.

### Names

A directive is called by its day and its name, such as `2026-12-07-flaky-login-test`, and so are its worktree and the branch of it. `--name` gives the name. Without it the name is the first five of your words, which often say little.

A small model can read your words and name the directive instead. Define an account with the model's API in `~/.config/borg/subscriptions.toml`, and name it as the `namer`:

```toml
namer = "haiku"

[[api]]
name = "haiku"
model = "claude-haiku-5-5"
key = "sk-ant-…"

[[api]]
name = "local"
url = "http://localhost:11434/v1/messages"   # Ollama; Anthropic's API without a url
model = "qwen3-coder"
```

- `namer` stands at the top of the file, with `size` and `use`: below the line of a block it would be read as part of that block.
- The `url` is an endpoint that takes the requests of Anthropic's Messages API. Amazon Bedrock has one, `https://bedrock-mantle.REGION.api.aws/anthropic/v1/messages`, which takes a Bedrock API key as the `key`.
- The file holds your keys: keep it readable by you alone, with `chmod 600`. `borg setup` writes a new one that way.
- A cube's `cube.toml` names a namer and holds no key: `namer = "local"`, or `namer = ""` for none.
- Your words are sent to that API. When it gives no name within ten seconds, the directive starts under its first words, and `borg new` says why.

A drone asks for no larger a model and no higher an effort than those of the directive you started, unless you allow it:

```sh
borg budget DIRECTIVE --size xl --effort max
```

`borg subscription` shows what a cube runs on. PLAN.md has the rest under "Subscriptions".

When a Claude Code drone runs out of its account's quota, borg marks what ran out as exhausted until the quota is back: the drone's model, where the account has other models left, or else the whole account. It hands the directive to a fresh body from the next account that has a model of its size, which carries on from the record. For Codex, pi and agy, and for drones on another machine, you mark an account yourself, and `borg handover DIRECTIVE --replace` moves a drone off it:

```sh
borg subscription max exhausted --model fable --for 14h   # one model of the account
borg subscription max exhausted --for 5h                  # all of it
borg subscription max available                           # all of it is back
```

## What a drone may do

A drone runs as your user account, without permission prompts. Nothing isolates it.

In a worktree of its own it commits freely. A push is refused. For a lasting step it asks with `borg act`: a commit in a tree it shares with you, landing its branch, a push, a pull request, or one command line. The step waits in your inbox with the exact diff or draft, and the vinculum does it when you accept. Words after `accept` or `refuse` go to the drone with your answer, and your words alone go to it in place of either: `borg answer N TEXT` leaves the step undone, and the drone asks again where it still stands. A grant lets a kind of step through without asking:

```sh
borg grant DIRECTIVE commit land
```

These limits guard against mistakes. They do not hold against a drone that works to get around them.

## Other machines

```sh
borg new --host buildbox --dir /srv/app "…"
```

starts the drone on a machine that Rex reaches, named as `rex -S` takes it. That machine needs git and the harness, signed in. Borg copies its own binary there. A machine of another platform gets the binary for that platform, which borg looks for beside its own: `make cross` builds them into `bin/`.

## Emacs

`lisp/borg.el` is the client. It needs `borg` on `exec-path`.

```elisp
(add-to-list 'load-path "/path/to/borg/lisp")
(require 'borg)
```

- `borg-inbox` shows what waits for you. `a` accepts, also a plan, `C-u a` accepts with a comment, `r` refuses with a comment, `d` shows the diff or draft, and `RET` jumps to the drone's terminal. `w` answers in words, also a drone that waits for yours; on a step, the words go to its drone in place of an accept or a refusal, and the step is left undone. Words are written in a buffer of their own, one for each item and kind of answer, as the words of a directive are, and `C-c C-c` sends them; where borg answers with an error, the words stay in it. An accept with a comment accepts what the step showed when `C-u a` opened its buffer, and borg refuses it where that has changed since; `C-u a` on the step then opens the buffer again for what it shows now. On the heading of a directive or a cube, `a` first opens the steps to approve under it, and pressed again accepts them all, after a question that names them. With a region it does so for the steps in it, and `A` for every step in the inbox. What an item says is shown as Markdown where Emacs has `markdown-ts-view-mode` and the tree-sitter grammars `markdown` and `markdown-inline`; on a link written as `[text](url)` outside a table, `RET` follows it. With the package [markdown-ts-appear](https://github.com/Thysrael/markdown-ts-appear) installed, tables are drawn with borders and fit the window, and quotes and code blocks have a border too. A link in a table shows its address when the mouse is on it. After the window has changed its width, `g` draws the tables again.
- A step to approve lists its commits and the files of its diff, each with the lines added and removed. `TAB` opens a file; those of a diff of up to 100 lines are open already. `d` shows the whole diff in magit, or for a commit in a tree you share, the magit status of that tree. `RET` on a file goes to that file there, and on a commit shows the commit. Without magit, and for a repository on another machine, `d` shows the diff in `diff-mode`.
- `borg-overview` shows the directives with their drones, and the areas.
- `i` in either buffer shows the inbox, `o` the overview, and `l` the record of the directive at point, as `borg record` does. `RET` shows the record too where the directive has no drone left.
- `k` in either buffer closes the directive at point after a question, as `borg close` does, and `C-u k` as `borg close --no-teardown` does.
- `borg-new` starts a directive; `c` in either buffer calls it. Inside a project of an area its menu starts with that project and area. Elsewhere the directive starts in the cube's directory. With `C-u` it asks for the cube's directory wherever you are. The menu says what the drone runs on when you name nothing, and offers the sizes, the efforts, the harnesses and the workflows; `-r` reads the reviews. `c` in the menu opens a buffer for the words of the directive, whose header says in one line what its drone would run on, its reviews with the size and effort of each, its workflow, where it would start, and its area and grants, or why it would not start. They are written in `markdown-ts-mode` where Emacs has that mode and the grammars of Markdown, and else in `text-mode`; `C-c C-c` starts the directive, `C-c C-k` cancels, and `C-c C-o` shows the menu again with what you chose, where `c` comes back to your words.
- `borg-area-add` starts a drone that proposes an area for a directory, the current project unless you name another.
- `borg-config` visits the default cube's `cube.toml`. With `C-u` it asks which settings to visit, of the files there are: a cube's `cube.toml`, `subscriptions.toml`, a workflow, or the `area.md` of an area. Each time you save the file, the echo area says in one line what a directive would start with, or why none would.
- `borg-presence-mode` tells borg which drone's terminal you are in, so that it types nothing there.
- `borg-accept-plan` accepts, after one question, the plan that the drone of the terminal you are in put up. It knows the plans that `borg-mode` or the inbox has read. With `borg-presence-mode` on, borg types nothing into that terminal, so the drone hears of it with your next prompt there. Bind it to a key of your own.

The mode line shows how many items wait.

## Tests

```sh
make test        # go vet, go test -race, and the byte-compiler and ERT for borg.el
make delivery    # mail delivery in real Rex terminals, with a stand-in harness
make reach       # drones on a second Rex server on this machine
```

`make test` looks for the Emacs packages below `ELISP`, which is `~/.emacs.d/lib` unless set, and for the tree-sitter grammars of Markdown in `GRAMMARS`, which is `~/.emacs.d/var/tree-sitter-grammars/darwin` unless set. Without the grammars it skips the tests of Markdown in the inbox and in the words of a directive, and without `markdown-ts-appear` those of what it draws. The other two start Rex sessions of their own, named `borg-…`, and end them.
