// Package policy holds borg's rules about what a drone does on its own: the
// shell commands the pre-tool hook refuses, and which actions a grant covers.
// The rules guard against mistakes; a drone that works to get around them is
// not held by them.
package policy

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// Actions a drone asks the vinculum for with `borg act`.
const (
	Commit = "commit" // commit files in a tree the drone shares
	Land   = "land"   // merge a directive's branch into the tree it was taken from
	Push   = "push"   // push a branch
	PR     = "pr"     // open a pull request
	Run    = "run"    // run one exact command line as the Queen
)

// Actions lists the actions in the order they are documented.
var Actions = []string{Commit, Land, Push, PR, Run}

// Grant returns the grant for an action; for Run, for one exact command
// line.
func Grant(action, command string) string {
	if action == Run {
		return Run + ":" + strings.TrimSpace(command)
	}
	return action
}

// CheckGrant reports what is wrong with a grant as the Queen wrote it, and
// returns it in the form grants are compared in.
func CheckGrant(grant string) (string, error) {
	grant = strings.TrimSpace(grant)
	if action, command, ok := strings.Cut(grant, ":"); ok && action == Run {
		if strings.TrimSpace(command) == "" {
			return "", fmt.Errorf("the grant %q names no command line", grant)
		}
		return Grant(Run, command), nil
	}
	if grant != Run && slices.Contains(Actions, grant) {
		return grant, nil
	}
	return "", fmt.Errorf("unknown grant %q: use commit, land, push, pr, or run:COMMAND LINE", grant)
}

// Allows reports whether one of the grants covers an action; for Run, the
// exact command line.
func Allows(grants []string, action, command string) bool {
	return slices.Contains(grants, Grant(action, command))
}

// Refused returns why a shell command line is refused, or "" when it is
// not: it skips the checks that keep lasting steps with the Queen, or it
// changes something on GitHub.
func Refused(line string) string {
	for _, words := range commands(line) {
		switch path.Base(words[0]) {
		case "git":
			if slices.Contains(words[1:], "--no-verify") {
				return "`--no-verify` skips the checks that keep pushes and protected branches with the Queen. Run the command without it."
			}
			if slices.ContainsFunc(words[1:], func(word string) bool {
				return strings.Contains(strings.ToLower(word), "core.hookspath=")
			}) {
				return "Setting `core.hooksPath` for a git command skips the checks that keep pushes and protected branches with the Queen. Run the command without it."
			}
		case "gh":
			if what := ghWrites(words[1:]); what != "" {
				return fmt.Sprintf("`gh %s` changes something on GitHub, and that is the Queen's to do. "+
					"Ask with `borg act pr` for a pull request, or with `borg act run -- gh …` for anything else.", what)
			}
		}
	}
	return ""
}

// ghReads are the gh commands that change nothing, by group; "" holds the
// commands without a group.
var ghReads = map[string][]string{
	"":            {"help", "version", "status", "search", "browse", "completion"},
	"alias":       {"list"},
	"attestation": {"verify", "download"},
	"auth":        {"status", "token"},
	"cache":       {"list"},
	"codespace":   {"list", "view", "logs"},
	"config":      {"get", "list"},
	"extension":   {"list", "search"},
	"gist":        {"list", "view", "clone"},
	"gpg-key":     {"list"},
	"issue":       {"list", "view", "status"},
	"label":       {"list"},
	"org":         {"list"},
	"pr":          {"list", "view", "status", "diff", "checks", "checkout"},
	"project":     {"list", "view", "item-list", "field-list"},
	"release":     {"list", "view", "download"},
	"repo":        {"list", "view", "clone"},
	"ruleset":     {"list", "view", "check"},
	"run":         {"list", "view", "watch", "download"},
	"secret":      {"list"},
	"ssh-key":     {"list"},
	"variable":    {"list", "get"},
	"workflow":    {"list", "view"},
}

// ghValueFlags are gh's own flags that take a value, ahead of the command.
var ghValueFlags = []string{"-R", "--repo", "--hostname"}

// ghWords returns the first two words of a gh command, such as "pr" and
// "create", without gh's own flags; none for a call that only asks for help.
func ghWords(args []string) []string {
	var words []string
	for i := 0; i < len(args) && len(words) < 2; i++ {
		switch {
		case slices.Contains(ghValueFlags, args[i]):
			i++
		case strings.HasPrefix(args[i], "-"):
			if args[i] == "--help" || args[i] == "-h" {
				return nil
			}
		default:
			words = append(words, args[i])
		}
	}
	if slices.Contains(args, "--help") {
		return nil
	}
	return words
}

// ghWrites returns the gh command, such as "pr create", when it is not known
// to change nothing.
func ghWrites(args []string) string {
	words := ghWords(args)
	if len(words) == 0 {
		return ""
	}
	if slices.Contains(ghReads[""], words[0]) {
		return ""
	}
	if words[0] == "api" {
		if ghAPIReads(args) {
			return ""
		}
		return "api"
	}
	if len(words) == 2 && slices.Contains(ghReads[words[0]], words[1]) {
		return ""
	}
	return strings.Join(words, " ")
}

// ghAPIReads reports whether a `gh api` call only reads: a GET, or a GraphQL
// query that is no mutation.
func ghAPIReads(args []string) bool {
	method, fields, graphql := "", false, false
	for i, arg := range args {
		switch {
		case arg == "-X" || arg == "--method":
			if i+1 < len(args) {
				method = strings.ToUpper(args[i+1])
			}
		case strings.HasPrefix(arg, "--method="):
			method = strings.ToUpper(strings.TrimPrefix(arg, "--method="))
		case strings.HasPrefix(arg, "-X") && len(arg) > 2:
			method = strings.ToUpper(arg[2:])
		case arg == "-f", arg == "-F", arg == "--field", arg == "--raw-field", arg == "--input",
			strings.HasPrefix(arg, "--field="), strings.HasPrefix(arg, "--raw-field="), strings.HasPrefix(arg, "--input="):
			fields = true
		case arg == "graphql":
			graphql = true
		}
	}
	if graphql {
		return (method == "" || method == "POST") && !strings.Contains(strings.ToLower(strings.Join(args, " ")), "mutation")
	}
	if method == "" {
		return !fields
	}
	return method == "GET"
}

// fetchers are programs whose arguments may end in git or gh without naming
// the program, as an address or the file to write does.
var fetchers = []string{"curl", "wget", "http", "https", "xh", "lynx", "w3m", "links", "aria2c"}

// known reports whether a word names a program that commands looks for behind
// a wrapper: one this package has a rule for, or a fetcher.
func known(word string) bool {
	name := path.Base(word)
	return name == "git" || name == "gh" || slices.Contains(fetchers, name)
}

// wrappers are the programs that run the command that follows them.
var wrappers = []string{"env", "command", "exec", "sudo", "nohup", "time", "timeout", "nice", "xargs", "builtin"}

// commands splits a shell command line into its simple commands, each as its
// words with the program first. Variable assignments and the programs that
// only run another one are left off the front. It reads quotes, leaves out
// the text of here-documents, and takes everything else for plain words:
// enough to recognise a command a drone wrote in the ordinary way.
func commands(line string) [][]string {
	var out [][]string
	var words []string
	var word strings.Builder
	var ends []string // of the here-documents that start on this line
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	endCommand := func() {
		endWord()
		for len(words) > 0 {
			name, _, assignment := strings.Cut(words[0], "=")
			switch {
			case assignment && name != "" && !strings.ContainsAny(name, "/-"):
				words = words[1:]
			case slices.Contains(wrappers, path.Base(words[0])):
				words = words[1:]
				// The wrapper's own options and their values go with
				// it, up to a program this package knows.
				for len(words) > 0 && strings.HasPrefix(words[0], "-") {
					words = words[1:]
				}
				if at := slices.IndexFunc(words, known); at > 0 {
					words = words[at:]
				}
			default:
				out = append(out, words)
				words = nil
			}
		}
		words = nil
	}
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		switch r := runes[i]; r {
		case '\'':
			inWord = true
			for i++; i < len(runes) && runes[i] != '\''; i++ {
				word.WriteRune(runes[i])
			}
		case '"':
			inWord = true
			for i++; i < len(runes) && runes[i] != '"'; i++ {
				if runes[i] == '\\' && i+1 < len(runes) {
					i++
				}
				word.WriteRune(runes[i])
			}
		case '\\':
			if i+1 < len(runes) {
				i++
				if runes[i] != '\n' {
					inWord = true
					word.WriteRune(runes[i])
				}
			}
		case ' ', '\t':
			endWord()
		case '<':
			if i+1 >= len(runes) || runes[i+1] != '<' || i+2 < len(runes) && runes[i+2] == '<' {
				inWord = true
				word.WriteRune(r)
				continue
			}
			// A here-document: the word after << ends its text.
			endWord()
			j := i + 2
			for j < len(runes) && strings.ContainsRune("- \t", runes[j]) {
				j++
			}
			start := j
			for j < len(runes) && !strings.ContainsRune(" \t\n;|&()<>", runes[j]) {
				j++
			}
			if end := strings.Trim(string(runes[start:j]), `'"\`); end != "" {
				ends = append(ends, end)
			}
			i = j - 1
		case '\n':
			endCommand()
			for _, end := range ends {
				for i+1 < len(runes) {
					rest := string(runes[i+1:])
					text, _, _ := strings.Cut(rest, "\n")
					i += len([]rune(text)) + 1
					if strings.TrimLeft(text, "\t") == end {
						break
					}
				}
			}
			ends = nil
		case ';', '|', '&', '(', ')', '`', '{', '}':
			endCommand()
		case '$':
			if i+1 < len(runes) && runes[i+1] == '(' {
				i++
				endCommand()
				continue
			}
			inWord = true
			word.WriteRune(r)
		default:
			inWord = true
			word.WriteRune(r)
		}
	}
	endCommand()
	return out
}
