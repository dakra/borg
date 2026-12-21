// Command borg is the vinculum and every client of it: the Queen's commands
// and the commands drones run from their shell tool.
package main

import (
	"fmt"
	"io"
	"os"
)

const usage = `borg lets one person work through many coding-agent sessions at once.

For the Queen:
  borg setup [--yes]           look at what this machine has for drones: Rex,
                               git, and the harnesses that are installed and
                               signed in. The first time it asks which of them
                               your drones run in, and at what size and effort,
                               and writes subscriptions.toml in borg's config
                               directory; --yes takes its own answers. After
                               that it checks the file, and the subscriptions
                               your cubes use, against the machine. With no
                               cube yet, it asks whether to make one
  borg new [--name NAME] [--area AREA] [--dir DIR | --cube-dir] [--host HOST]
           [--size SIZE | --model MODEL] [--effort EFFORT] [--harness HARNESS]
           [--worktree] [--grant GRANT]… [--workflow NAME] [--reviews LIST]
           [--dry-run] [WORDS]
                               start a directive with a drone, in DIR as it is or
                               in a worktree of its own taken from DIR. Without
                               DIR it starts in the area's first project; else in
                               the project of an area that holds the current
                               directory; else in the cube's directory, which
                               --cube-dir asks for outright; else where you are.
                               A directive that starts in a project of an area is
                               that area's. The drone runs on a model of the
                               size, of s, m, l and xl, from the first
                               subscription that has one, or on the model that
                               is named, at the effort, of low, medium, high,
                               xhigh and max. --harness names the harness. What
                               you leave out, the cube's cube.toml says, else
                               subscriptions.toml. With --host it runs on
                               another machine, named as Rex names it, and DIR
                               is a directory there. Without NAME the directive
                               is named by the model of the cube's namer, and
                               by its first words where there is none.
                               --workflow names how its drone works with you:
                               talk or auto, or a file NAME.md of yours in the
                               workflows directory of borg's config directory;
                               without it, the one its area names, else the
                               cube's. --reviews names the reviews of its work
                               in place of its workflow's, as a workflow names
                               them and with commas between them, as in
                               'other?,claude:xl:max'; none is for no reviews.
                               --dry-run says what it would start with, what
                               its drone would run on and how its work would be
                               reviewed, and starts nothing
  borg ls [--all]              directives that are not closed, their drones, and
                               the areas
  borg inbox [N] [--all]       what needs you in all your cubes, or one item in
                               full. An item of another cube than the default
                               one is named CUBE:N
  borg answer N… [accept|refuse] [TEXT]
                               answer an item: words for its drone, or accept
                               or refuse for an approval and accept for a
                               result or a plan; accept or words close a
                               notice. Words alone leave an approval undone.
                               accept and refuse also answer several items at
                               once. With --seen SEAL an approval is accepted
                               only while it shows the draft that
                               borg inbox N --json gave that seal
  borg close DIRECTIVE         close a directive: its drones end and its
                               worktrees are removed, each after the teardown
                               command of its area; --no-teardown removes them
                               without it
  borg grant DIRECTIVE [GRANT…] [--revoke GRANT]…
                               show or change what is done without asking you:
                               commit, land, push, pr, "run:COMMAND LINE"
  borg handover DIRECTIVE      give a directive a fresh body; --replace closes
                               the terminal of a drone that still runs, and
                               --size SIZE and --effort EFFORT pick the body at
                               another size or effort
  borg budget DIRECTIVE [--depth N] [--bodies N] [--size SIZE] [--effort EFFORT]
                               show or change what a directive may start: how
                               deep its requests go, how many drones run at
                               once, and the highest size and effort a request
                               may name
  borg subscription            what drones run on: the size and effort of one
                               that names none, and the subscriptions the cube
                               uses, in its order, with their models and their
                               state
  borg subscription NAME exhausted [--model MODEL] [--for 5h] | available [--model MODEL]
                               say that a subscription's quota ran out, or is
                               back: for all its models, or for one
  borg usage [DIRECTIVE]       the bodies that were started and how long they
                               ran, by subscription and by directive
  borg record DIRECTIVE        what happened in a directive, oldest first: what
                               you and its asker said, its record, its inbox
                               items and its drones
  borg area add [DIR]          start a drone in a directory, the current one
                               without DIR, which proposes an area for it
  borg pin AREA ENTRY          pin an entry of an area: it comes first and does
                               not expire; --remove takes the pin away
  borg presence BLOCK|--none   say which drone's terminal you are in
  borg watch                   the stream of changes
  borg cube init [NAME] [--dir DIR] [--home HOME] [--use SUBSCRIPTIONS]
           [--yes] [--no-guide]
                               make a cube for the current directory, and start
                               a drone there that helps you set it up. It asks
                               for the name, the directory, where the cube's
                               records go and the subscriptions it uses, of
                               those in borg's config directory; --use names
                               them, separated by spaces or commas, and --yes
                               takes its own answers
  borg cube add NAME HOME [--dir DIR]
                               create a cube, or register an existing home
  borg cube set-dir NAME DIR | --none
                               set the cube's directory, where a directive
                               starts that names no other place
  borg cube edit [NAME]        change a cube's settings: open its cube.toml in
                               your editor, $VISUAL or else $EDITOR, and say
                               then what a directive would start with
  borg cube ls                 the cubes
  borg cube default NAME       choose the default cube
  borg vinculum [stop|status]  run, stop or look at a cube's vinculum

For a drone:
  borg brief                   who it is, its directive and the record
  borg note [-k KIND] TEXT     add to the directive's record
  borg request AREA --workspace worktree|shared|none --name NAME
           [--size SIZE] [--effort EFFORT] [--review] [--harness HARNESS]
           [--dir DIR] TEXT
                               hand work to an area under a name, to a drone on
                               a model of the size, at the effort; --review
                               picks one of another vendor, and --harness one
                               on that harness
  borg ask TARGET TEXT         a quick question to an area, a drone or "asker";
                               "queen" puts it in the Queen's inbox
  borg settle N                close a question the Queen answered in the terminal
  borg reply [--to N] TEXT     answer a question
  borg report TEXT             the directive's result, for its asker
  borg plan TEXT               put up the plan for the Queen to accept, where
                               the directive's workflow has her accept it
  borg review [--only NAME]… TEXT
                               have the work reviewed as the directive the
                               Queen started names, else its workflow: a drone
                               for each review, or each that --only names,
                               which reports as mail
  borg mail                    fetch waiting mail
  borg handover [--size SIZE] [--effort EFFORT] [TEXT]
                               hand the directive to a fresh body, of another
                               size or at another effort when the work is above
                               the drone's
  borg act commit|land|push|pr|run|area …
                               ask for a lasting step: done at once under a
                               grant, else put in the Queen's inbox. An area,
                               or a change to one, is always hers to approve
  borg close DIRECTIVE         close a directive the drone requested

For both:
  borg area [NAME]             the areas, or one area's rules and what it knows
  borg learn AREA --checked FILE|TEXT [--expires DAY|30d] TEXT
                               add an entry to an area, with what it was
                               checked against
  borg expire AREA ENTRY --why TEXT
                               take an entry out of an area
  borg search [--area AREA] [--limit N] WORD…
                               look for words in mail, records and transcripts

The Queen's commands take --cube NAME and, where it makes sense, --json.
`

// env is where a command reads and writes.
type env struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	// q is what asker returned.
	q *asker
}

var commands = map[string]func(e *env, args []string) error{
	"new":          cmdNew,
	"ls":           cmdLs,
	"watch":        cmdWatch,
	"cube":         cmdCube,
	"setup":        cmdSetup,
	"vinculum":     cmdVinculum,
	"budget":       cmdBudget,
	"subscription": cmdSubscription,
	"usage":        cmdUsage,
	"record":       cmdRecord,
	"grant":        cmdGrant,
	"inbox":        cmdInbox,
	"answer":       cmdAnswer,
	"close":        cmdClose,
	"act":          cmdAct,
	"settle":       cmdSettle,
	"git-hook":     cmdGitHook,
	"presence":     cmdPresence,
	"area":         cmdArea,
	"learn":        cmdLearn,
	"expire":       cmdExpire,
	"pin":          cmdPin,
	"search":       cmdSearch,
	"brief":        cmdBrief,
	"note":         cmdNote,
	"request":      cmdRequest,
	"ask":          cmdAsk,
	"reply":        cmdReply,
	"report":       cmdReport,
	"plan":         cmdPlan,
	"review":       cmdReview,
	"mail":         cmdMail,
	"handover":     cmdHandover,
	"hook":         cmdHook,
	"drone-exec":   cmdDroneExec,
	"link":         cmdLink,
}

func main() {
	e := &env{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr}
	if len(os.Args) < 2 {
		fmt.Fprint(e.stderr, usage)
		os.Exit(2)
	}
	switch name := os.Args[1]; name {
	case "help", "-h", "--help":
		fmt.Fprint(e.stdout, usage)
	case "version", "--version":
		fmt.Fprintln(e.stdout, "borg", version)
	default:
		cmd, ok := commands[name]
		if !ok {
			fmt.Fprintf(e.stderr, "borg: unknown command %q\n\n%s", name, usage)
			os.Exit(2)
		}
		if err := cmd(e, os.Args[2:]); err != nil {
			fmt.Fprintf(e.stderr, "borg: %v\n", err)
			os.Exit(1)
		}
	}
}
