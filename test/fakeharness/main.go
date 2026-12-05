// Command fakeharness stands in for a coding-agent harness in tests. It
// runs in a Rex tab as a drone would: it takes a first prompt and then lines
// typed into its terminal, calls borg's hooks around each turn, reports its
// state to Rex, and does what the text it is given says in these lines:
//
//	do: COMMAND                   run a shell command; what `borg brief` and
//	                              `borg mail` print is followed in turn
//	sleep: DURATION               stay busy for a while
//	after N reports: COMMAND      run a command once N reports have arrived
//
// What it received is logged to log/NAME.log next to the binary, NAME being
// the drone's designation.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type fake struct {
	session string
	log     *os.File

	reports int    // reports seen in mail
	after   int    // run then once this many have arrived
	then    string // the command to run then
}

func main() {
	session := flag.String("session", "", "the session id the vinculum chose")
	cloneOf := flag.String("clone-of", "", "the session this one is a clone of")
	flag.Parse()

	f := &fake{session: *session}
	if self, err := os.Executable(); err == nil {
		dir := filepath.Join(filepath.Dir(self), "log")
		os.MkdirAll(dir, 0o755)
		f.log, _ = os.OpenFile(filepath.Join(dir, os.Getenv("BORG_DRONE")+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	}

	f.status("working")
	source := "startup"
	if *cloneOf != "" {
		source = "fork"
	}
	f.say(f.hook("start", map[string]string{"source": source}).context())
	f.turn(strings.Join(flag.Args(), " "))

	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadString('\n')
		if line = clean(line); line != "" {
			f.turn(line)
		}
		if err != nil {
			return
		}
	}
}

// paste matches the markers a terminal puts around pasted text.
var paste = regexp.MustCompile(`\x1b\[20[01]~`)

func clean(line string) string {
	return strings.TrimSpace(paste.ReplaceAllString(line, ""))
}

func (f *fake) logf(format string, args ...any) {
	if f.log != nil {
		fmt.Fprintf(f.log, "%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
	}
}

func (f *fake) say(text string) {
	if text != "" {
		fmt.Println(text)
	}
}

// status reports the harness's state to Rex.
func (f *fake) status(state string) {
	fmt.Printf("\x1b]7501;state=%s:app=borg-fake\x1b\\", state)
}

// hookResult is what a hook printed, in Claude Code's hook protocol.
type hookResult struct {
	HookSpecificOutput struct {
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

func (r hookResult) context() string { return r.HookSpecificOutput.AdditionalContext }

func (f *fake) hook(event string, input map[string]string) hookResult {
	input["session_id"] = f.session
	stdin, _ := json.Marshal(input)
	cmd := exec.Command("borg", "hook", "fake", event)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.Output()
	var res hookResult
	if err != nil {
		f.logf("hook %s failed: %v", event, err)
		return res
	}
	if len(bytes.TrimSpace(out)) > 0 {
		if err := json.Unmarshal(out, &res); err != nil {
			f.logf("hook %s printed %q", event, out)
		}
	}
	return res
}

// turn is one turn: a submitted prompt, the work it asks for, and whatever
// the stop hook hands over to keep the turn going.
func (f *fake) turn(prompt string) {
	f.status("working")
	f.logf("prompt %q", prompt)
	added := f.hook("prompt", map[string]string{"prompt": prompt}).context()
	if added != "" {
		f.logf("attached %q", added)
	}
	if strings.Contains(prompt, "`borg brief`") {
		f.follow(f.sh("borg brief"))
	}
	f.follow(prompt)
	f.follow(added)
	for {
		stop := f.hook("stop", map[string]string{})
		if stop.Decision != "block" {
			break
		}
		f.logf("handed over %q", stop.Reason)
		f.follow(stop.Reason)
	}
	f.status("done")
	f.logf("turn ended")
}

var afterReports = regexp.MustCompile(`^after (\d+) reports?: (.+)$`)

// follow does what the lines of a text say.
func (f *fake) follow(text string) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "--- report from "):
			f.reports++
		case strings.HasPrefix(line, "do: "):
			command := strings.TrimPrefix(line, "do: ")
			out := f.sh(command)
			if strings.HasPrefix(command, "borg brief") || strings.HasPrefix(command, "borg mail") {
				f.follow(out)
			}
		case strings.HasPrefix(line, "sleep: "):
			if d, err := time.ParseDuration(strings.TrimPrefix(line, "sleep: ")); err == nil {
				time.Sleep(d)
			}
		default:
			if m := afterReports.FindStringSubmatch(line); m != nil {
				f.after, _ = strconv.Atoi(m[1])
				f.then = m[2]
			}
		}
	}
	if f.then != "" && f.reports >= f.after {
		command := f.then
		f.then = ""
		f.sh(command)
	}
}

// sh runs a shell command, as a harness's shell tool would, and returns
// what it printed.
func (f *fake) sh(command string) string {
	out, err := exec.Command("sh", "-c", command).CombinedOutput()
	f.logf("ran %q: %v\n%s", command, err, out)
	f.say("$ " + command + "\n" + string(out))
	return string(out)
}
