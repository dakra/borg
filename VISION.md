# Borg

Status: vision. Nothing described here is built.
The build plan is in [PLAN.md](PLAN.md).

Borg lets one person work through many coding-agent sessions at once.
The Collective holds what lasts: its memory, its work in flight and its rules.
Sessions plug into it, do work and go; nothing that matters lives in a session alone.
The person it serves is the Queen: connected to all of it, able to look anywhere, and the only source of authority.

## Principles

- **The Collective is the system.** Memory, directives and rules are the substance. Messaging between sessions is plumbing.
- **Bodies are interchangeable.** Any drone can be replaced by a fresh one that reads the record, including the one the Queen is talking to.
- **Work is addressed to an area, a size of model and an effort,** not to a particular session or model.
- **No harness is special.** Borg works with Claude Code, Codex, pi and the Antigravity CLI, and nothing in its core is specific to one of them.
- **Resistance is expected.** A drone pushes back on its asker, the Queen included, and says when a request belongs elsewhere or is above it.
- **Mechanism over instruction.** Where an action matters, a rule is enforced by what a drone can do, not by what it was told.

## The parts

### Cubes

A cube is one independent Collective, with its own memory, directives, rules, subscriptions and vinculum.

- Nothing is shared between cubes. A drone belongs to the cube that started it and reaches no other.
- Each cube spends its own subscriptions.
- The Queen sees all her cubes in one inbox.

### Areas

An area holds the lasting knowledge of one domain, such as infrastructure, frontend or marketing.

- Its summary is small: dated entries, each naming its source, each a plain file of its own under git.
- Its history is the kept session transcripts and messages. They are searched, never loaded whole.
- Every drone's brief lists one line per area, and a drone reads an area when the work needs it.
- Reading an area for an answer is different from working in it. A drone working in an area receives its news and assimilates what it learned.
- A decision that binds everyone working in an area is recorded in the area.
- An area's rules say what its drones can reach, such as machines and connectors, and hold its standing grants.
- A drone may propose a new area. The Queen approves it.

### Directives

A directive is one line of work, with a name and a record of its own.

- It starts with the Queen's words. They travel down the chain unchanged, so every drone can read what was actually said.
- Its record is complete enough for a fresh body to take the work over.
- It carries its grants, its budget and its commit setting.
- A request from a drone to an area creates a child directive with its own record when it is real work, and none when it is a quick question. A parent cannot close while a child is open.
- A request names its workspace: a new worktree taken from the asker's branch, the asker's tree shared, or none. The asker decides, and the area says what suits the project.

### Drones

A drone is one harness session in a Rex terminal, known by a stable designation.
It runs on the Queen's machine or on another that Rex reaches.

- A drone starts by fetching its brief from the vinculum: who it is, what it is asked to do, the areas and the directive's record.
- A drone answers to whoever asked it: the Queen or another drone. There is no main drone, and the Queen sits at the top of as many chains as she likes.
- A drone serves one asker at a time and is never interrupted by a new request. A request to an area gets a fresh body. A request to a specific busy drone gets its clone.
- A clone answers a question and goes away, or takes new work under a clear assignment of its own.
- A drone that exists but is waiting is dormant.
- When a drone fills up, it writes what matters into the record and a fresh body takes over. This hand over is the main way context is renewed. Compact and clear remain conveniences inside one harness.
- A harness's built-in subagents count as the drone itself and are for small tasks only.

### Subscriptions and sizes

- The Queen maintains the list of subscriptions that may be used. Borg knows which model of each vendor is of which size, and she can say otherwise. A body uses only what is on that list.
- A drone asks for a size and an effort, optionally with a constraint such as "a different vendor than the builder". The vinculum picks the concrete body from the list and from what is left of each quota.
- When a quota runs out, the vinculum switches to another vendor at the same size. It never goes down a size silently: when no body of that size is left, the directive parks or asks the Queen.
- The vinculum tracks usage per subscription and per directive.
- Drones may propose changes to which model is of which size from experience.

### The vinculum

The vinculum is the one long-running part of a cube.
It knows the drones, carries messages between them and the Queen, keeps the directive records and the inbox, picks bodies, enforces grants and budgets, and performs the lasting actions that drones ask for.
Only the vinculum touches the Collective's files; every session reads and writes through it.
Terminals belong to Rex: the vinculum starts, observes and addresses drones through it, and rexel shows them in Emacs.

## How work flows

1. The Queen starts a directive by talking to a drone. It finishes on its own unless it needs her word.
2. That drone reads the areas it needs and hands real work to other areas. Each request names an area, a size, an effort and a workspace.
3. Questions climb the chain. Only what nobody below the Queen can settle reaches her.
4. Drones talk across areas directly, where the Queen can see it.
5. A drone that finds a task above it says so, and a stronger body picks the work up from the record.
6. Review goes to a different vendor than the builder by default. A drone may depart from that where it does not fit.

The Queen speaks at the top of a chain by default.
She may also speak to any drone directly; the vinculum passes her words up the chain verbatim, and the drone reports what it changed.

### Finishing a directive

- The drone at the top states that the request is met and shows the evidence. Review comes before anything is called done.
- What was learned is assimilated into the areas, and each area's entries are consolidated and old ones expired.
- The record gets a closing account: what was done, what was decided, what is left open.
- The result returns to the asker.
- Its drones are ended and its worktrees removed. Work that has not landed is never torn down.

A directive is **delivered** when the work is done and waits for the Queen's word to merge or publish, and **closed** when nothing is left.
With the commit setting "the Queen checks first", it closes when she accepts.
With auto-commit, it closes itself after review and assimilation.

## Memory

- What a drone learns enters an area without the Queen's prior approval, provided the entry is checked, dated and reversible.
- The Queen approves new areas, pinned entries and changes to an area's rules.
- Every entry is written through the vinculum. One body at a time consolidates an area.
- An area changes entry by entry, never by a whole rewrite.
- An entry is checked against the code where there is code, and against the Queen's dated decisions and outside numbers where there is none.
- An entry whose cited source has changed since it was checked is shown as unverified.
- An entry from a session that read outside content, such as web pages, issues or mail, is marked as such.

## Authority

- Nothing lasting or outward happens without a grant. A grant sits on a directive, given when it starts, or stands on an area.
- Authority only narrows on the way down a chain. What the Queen allowed at the top is the ceiling for everything beneath.
- Only the Queen's words carry her authority. The vinculum records who said what, and outside content never carries authority.
- Work inside a drone's own workspace is free. Lasting and shared actions (merge, deploy, change an area's rules), outward actions (post, email, pay) and spending each need a grant.
- In a worktree of its own a drone commits freely, and landing the branch is the lasting step. In a shared tree the commit itself is.
- Each directive is set to auto-commit or to "the Queen checks first", and the setting can change. Pushing and merging are the Queen's unless granted for that directive.
- Each directive has a budget: a ceiling on bodies, depth, size and effort, with defaults the Queen can raise. Within it, the asker picks the cheapest body that fits.
- A drone does not perform a lasting or outward action itself. It asks the vinculum, which acts at once under a grant and otherwise puts the request in the inbox.
- The Queen approves the thing itself: the exact draft or diff, not a description of it.
- A directive that needs the Queen's word parks. The others carry on.
- A request from a session that read outside content is marked as such, and such a session holds no standing grants.
- These limits guard against mistakes and overreach. They do not hold against a drone that works to get around them; that takes isolation.

## The Queen's view

- **One inbox,** for all her cubes, holding only what needs her: questions that climbed a chain, diffs to check, approvals, proposed areas, parked directives, and results of directives she is not in conversation with. Progress is never an inbox item.
- **Each item stands on its own:** the question, the options, a recommendation, what is waiting on it, and the exact draft or diff.
- **Grouped by cube and directive,** with the area as a label to filter on.
- **Answered in place or at the drone.** Short answers and approvals happen in the list; anything that needs discussion is a jump into the drone's terminal. The vinculum carries her answer down the chain as hers.
- **Conversations stay in the terminals,** as many side by side as she likes.
- A question from the directive she is in arrives in that conversation and in the inbox, and an answer in either place closes it. Items from other directives never enter the conversation.
- An approval is closed only by her, in the inbox.
- Returning to a directive, its drone walks her through what is waiting there.
- The inbox shows a quiet count. A notification is sent only for a directive parked on her, and she can switch that off.
- An overview lists directives, drones and areas, with a jump into any terminal through rexel.
- Only the drones she talks to open in Emacs. Every other is a jump away.

The interface is Emacs first.
Inbox items live in the vinculum, so every client shows the same list and an answer anywhere closes the item everywhere.
On the phone, the Rex app opens any drone, and a plain shell there lists the inbox and takes answers.

## Glossary

| Term | Meaning |
|---|---|
| Collective | The whole system: memory, directives, rules and the drones plugged into them |
| Cube | One independent Collective, with its own vinculum and subscriptions |
| Queen | The one person the Collective serves |
| Drone | One harness session; an interchangeable body |
| Designation | A drone's stable name |
| Vinculum | The daemon that connects everything in a cube |
| Area | The lasting knowledge of one domain |
| Directive | One line of work, with the Queen's words and a record |
| Asker | Whoever a drone answers to for a directive: the Queen or another drone |
| Brief | What the vinculum tells a body about who it is and what it is asked to do |
| Assimilate | Write what was learned into an area |
| Hand over | A fresh body takes a directive from its record |
| Dormant | A drone that exists but is parked or waiting |
| Size | How large a model is: `s`, `m`, `l` or `xl`, one model of each vendor. Work is addressed to a size and an effort |
| Grant | Permission for a lasting or outward action, on a directive or an area |
| Budget | A directive's ceiling on bodies, depth, size and effort |

Compact, clear, inbox and subscription keep their ordinary meanings.

## Later

- **Standing directives.** "Whenever X happens, do Y" is a request the Queen made once, in advance, with grants and budget fixed at that time. Sources are a schedule, an outside event, or an inside event such as a feature shipping. They live with the area they concern as part of its rules; drones may propose them, and each has a rate limit and a budget. Scripts do the watching, and a body starts only when something matched.
- **Web and mobile clients** for the inbox and the overview.
- **Isolation.** A sandbox, a separate account or a machine without credentials for drones that read outside content, so that limits hold against a drone that works to get around them.

## Open

- What entries in areas without code are checked against is the weak spot in memory.
- No published results exist beyond about three months for memory shared by concurrent agents.
