package policy

import (
	"reflect"
	"testing"
)

func TestCommands(t *testing.T) {
	for line, want := range map[string][][]string{
		"git status":                                   {{"git", "status"}},
		"cd /x && git push --no-verify origin":         {{"cd", "/x"}, {"git", "push", "--no-verify", "origin"}},
		`git commit -m "about --no-verify" a.txt`:      {{"git", "commit", "-m", "about --no-verify", "a.txt"}},
		"FOO=1 BAR=2 env -i sudo gh pr create":         {{"gh", "pr", "create"}},
		"echo $(gh pr list) | cat; `gh issue close 3`": {{"echo"}, {"gh", "pr", "list"}, {"cat"}, {"gh", "issue", "close", "3"}},
		"git \\\n  push":                               {{"git", "push"}},
		"echo 'a;b' \"c|d\" e\\ f":                     {{"echo", "a;b", "c|d", "e f"}},
		"":                                             nil,
		"  ;; && ":                                     nil,
		"/opt/homebrew/bin/gh repo delete x":           {{"/opt/homebrew/bin/gh", "repo", "delete", "x"}},
		"xargs -n 1 gh issue close":                    {{"gh", "issue", "close"}},
		"a=b":                                          nil,
	} {
		if got := commands(line); !reflect.DeepEqual(got, want) {
			t.Errorf("commands(%q)\n got %q\nwant %q", line, got, want)
		}
	}
}

func TestRefused(t *testing.T) {
	refused := []string{
		"git push --no-verify",
		"cd repo && git commit --no-verify -m x",
		"timeout 60 git push --no-verify",
		"timeout 120 gh pr merge 3",
		"cat <<EOF\nnotes\nEOF\ngh pr merge 3",
		"git -c core.hooksPath=/dev/null push",
		"git --config-env=core.hookspath=NONE commit -m x",
		"gh pr create --title x",
		"gh -R me/repo pr merge 3",
		"gh issue comment 3 -b hello",
		"gh release create v1",
		"gh repo delete me/x --yes",
		"gh api -X POST repos/me/x/issues",
		"gh api repos/me/x/issues -f title=x",
		"gh api --method=DELETE repos/me/x",
		"gh api graphql -f query='mutation { addStar }'",
		"gh auth login",
		"gh workflow run deploy.yml",
		"gh unknown-extension do",
		"echo ok; /usr/local/bin/gh pr close 2",
	}
	for _, line := range refused {
		if Refused(line) == "" {
			t.Errorf("%q is not refused", line)
		}
	}
	allowed := []string{
		"git push",
		"git commit -m 'no --no-verify here'",
		"cat > release.sh <<EOF\ngh release create v1\nEOF",
		"cat <<-'END' > notes.txt && git add notes.txt\n\tgh pr merge 3\n\tEND\ngit status",
		"wc -l <<< 'gh pr merge 3'",
		"git config core.hooksPath .husky",
		"echo --no-verify",
		"gh pr list",
		"gh pr view 3 --json title",
		"gh -R me/repo issue view 3",
		"gh api repos/me/x/pulls",
		"gh api -X GET repos/me/x/pulls -f state=open",
		"gh api graphql -f query='query { viewer { login } }'",
		"gh search issues borg",
		"gh auth status",
		"gh run view 3 --log",
		"gh --help",
		"gh pr create --help",
		"gh",
		"ls gh",
		"grep gh pr create notes.txt",
	}
	for _, line := range allowed {
		if why := Refused(line); why != "" {
			t.Errorf("%q is refused: %s", line, why)
		}
	}
}

func TestOutside(t *testing.T) {
	for name, want := range map[string]bool{
		"WebFetch": true, "WebSearch": true, "mcp__github__get_issue": true, "read_url_content": true,
		"search_web": true, "browser_subagent": true,
		"Bash": false, "Read": false, "Grep": false, "run_command": false, "view_file": false, "grep_search": false,
	} {
		if got := OutsideTool(name); got != want {
			t.Errorf("OutsideTool(%q) = %v", name, got)
		}
	}
	for line, want := range map[string]bool{
		"curl -s https://example.com/x | jq .":     true,
		"wget example.com/file":                    true,
		"gh issue view 3":                          true,
		"gh -R me/x pr diff 3":                     true,
		"gh auth status":                           false,
		"gh --version":                             false,
		"gh pr list --help":                        false,
		"cd x && http GET api.example.com":         true,
		"curl":                                     true,
		"curl -s http://localhost:3000/health":     false,
		"curl 127.0.0.1:8080/x -o out.json":        false,
		"curl -H 'X: y' http://[::1]:9/":           false,
		"curl localhost:3000 https://example.com/": true,
		"git fetch":                                false,
		"echo curl":                                false,
		"make test":                                false,
	} {
		if got := OutsideCommand(line) != ""; got != want {
			t.Errorf("OutsideCommand(%q) = %v", line, got)
		}
	}
}

func TestGrants(t *testing.T) {
	for in, want := range map[string]string{
		"commit": "commit", " land ": "land", "push": "push", "pr": "pr",
		"run: make deploy ": "run:make deploy", "run:git push origin main": "run:git push origin main",
	} {
		if got, err := CheckGrant(in); err != nil || got != want {
			t.Errorf("CheckGrant(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "run", "run:", "run:  ", "deploy", "commit:x"} {
		if got, err := CheckGrant(in); err == nil {
			t.Errorf("CheckGrant(%q) = %q, want an error", in, got)
		}
	}
	grants := []string{"commit", "run:make deploy"}
	for _, c := range []struct {
		action, command string
		want            bool
	}{
		{Commit, "", true}, {Land, "", false}, {Run, "make deploy", true}, {Run, " make deploy\n", true},
		{Run, "make deploy --force", false}, {Run, "", false}, {Push, "", false},
	} {
		if got := Allows(grants, c.action, c.command); got != c.want {
			t.Errorf("Allows(%s, %q) = %v", c.action, c.command, got)
		}
	}
}
