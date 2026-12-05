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
  borg new [--name NAME] [--area AREA] [--dir DIR] [--harness HARNESS] [--model MODEL] [WORDS]
                               start a directive with a drone
  borg ls                      directives, their drones, and the areas
  borg handover DIRECTIVE      give a directive a fresh body; --replace closes
                               the terminal of a drone that still runs
  borg budget DIRECTIVE [--depth N] [--bodies N]
                               show or raise what a directive may start
  borg presence BLOCK|--none   say which drone's terminal you are in
  borg watch                   the stream of changes
  borg cube add NAME HOME      create a cube, or register an existing home
  borg cube ls                 the cubes
  borg cube default NAME       choose the default cube
  borg vinculum [stop|status]  run, stop or look at a cube's vinculum

For a drone:
  borg brief                   who it is, its directive and the record
  borg note [-k KIND] TEXT     add to the directive's record
  borg request AREA --workspace worktree|shared|none [--name NAME] [--dir DIR] TEXT
                               hand work to an area
  borg ask TARGET TEXT         a quick question to an area, a drone or "asker"
  borg reply [--to N] TEXT     answer a question
  borg report TEXT             the directive's result, for its asker
  borg mail                    fetch waiting mail
  borg handover [TEXT]         hand the directive to a fresh body

For both:
  borg area [NAME]             the areas, or one area's rules

The Queen's commands take --cube NAME and, where it makes sense, --json.
`

// env is where a command reads and writes.
type env struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

var commands = map[string]func(e *env, args []string) error{
	"new":        cmdNew,
	"ls":         cmdLs,
	"watch":      cmdWatch,
	"cube":       cmdCube,
	"vinculum":   cmdVinculum,
	"budget":     cmdBudget,
	"presence":   cmdPresence,
	"area":       cmdArea,
	"brief":      cmdBrief,
	"note":       cmdNote,
	"request":    cmdRequest,
	"ask":        cmdAsk,
	"reply":      cmdReply,
	"report":     cmdReport,
	"mail":       cmdMail,
	"handover":   cmdHandover,
	"hook":       cmdHook,
	"drone-exec": cmdDroneExec,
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
