package githook

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func repo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hooks")
	for range 2 {
		if err := Write(dir, "/opt/the borg/bin/borg"); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != len(Names) {
		t.Fatalf("%d files for %d hooks", len(entries), len(Names))
	}
	info, err := os.Stat(filepath.Join(dir, "pre-push"))
	if err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("pre-push: %v, %v", info, err)
	}
	if script, _ := os.ReadFile(filepath.Join(dir, "pre-push")); string(script) != "#!/bin/sh\nexec '/opt/the borg/bin/borg' git-hook pre-push \"$@\"\n" {
		t.Errorf("pre-push is %q", script)
	}
}

func TestEnvAndStrip(t *testing.T) {
	work := repo(t)
	other := t.TempDir() // no repository
	base := []string{"HOME=/h", HooksEnv + "=/cube/githooks", BranchEnv + "=borg/x",
		DirsEnv + "=" + strings.Join([]string{work, other, work}, string(os.PathListSeparator))}

	added := Env(base)
	want := map[string]string{
		"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "core.hooksPath", "GIT_CONFIG_VALUE_0": "/cube/githooks",
		keyEnv: "GIT_CONFIG_KEY_0", reposEnv: filepath.Join(work, ".git"),
	}
	for k, v := range want {
		if added[k] != v {
			t.Errorf("%s = %q, want %q", k, added[k], v)
		}
	}
	if len(added) != len(want) {
		t.Errorf("Env added %v", added)
	}
	if Env([]string{"HOME=/h"}) != nil {
		t.Error("Env added settings without a hooks directory")
	}

	// The Queen's own settings from the environment stay ahead of borg's,
	// and come back when borg's are taken out.
	hers := []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=Q", "GIT_CONFIG_KEY_1=a.b", "GIT_CONFIG_VALUE_1=c"}
	env := append(slices.Clone(hers), base...)
	added = Env(env)
	if added["GIT_CONFIG_COUNT"] != "3" || added["GIT_CONFIG_KEY_2"] != "core.hooksPath" || added[keyEnv] != "GIT_CONFIG_KEY_2" {
		t.Errorf("after her two settings, Env added %v", added)
	}
	for k, v := range added {
		env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, k+"=") })
		env = append(env, k+"="+v)
	}
	got := Strip(env)
	slices.Sort(got)
	wantEnv := append(slices.Clone(hers), "HOME=/h")
	slices.Sort(wantEnv)
	if !slices.Equal(got, wantEnv) {
		t.Errorf("Strip left %q, want %q", got, wantEnv)
	}
	if got := Strip([]string{"HOME=/h", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/x", keyEnv + "=GIT_CONFIG_KEY_0"}); !slices.Equal(got, []string{"HOME=/h"}) {
		t.Errorf("Strip left %q", got)
	}
}

func TestRefusal(t *testing.T) {
	work := repo(t)
	scratch := repo(t)
	t.Setenv(reposEnv, filepath.Join(work, ".git"))
	line := func(ref string) []byte {
		return []byte("0000000000000000000000000000000000000000 1111111111111111111111111111111111111111 " + ref + "\n")
	}
	prepared := []string{"prepared"}

	if Refusal("pre-push", []string{"origin", "url"}, nil) == "" {
		t.Error("a push is not refused")
	}
	if why := Refusal("pre-commit", nil, nil); why != "" {
		t.Errorf("pre-commit is refused: %s", why)
	}

	t.Chdir(work)
	t.Setenv(BranchEnv, "")
	if why := Refusal("reference-transaction", prepared, line("refs/heads/main")); !strings.Contains(why, "borg act commit") {
		t.Errorf("a commit in a shared tree: %q", why)
	}
	for _, ref := range []string{"HEAD", "ORIG_HEAD", "refs/stash", "refs/remotes/origin/main", "refs/tags/v1"} {
		if why := Refusal("reference-transaction", prepared, line(ref)); why != "" {
			t.Errorf("%s is refused: %s", ref, why)
		}
	}
	for _, state := range []string{"preparing", "committed", "aborted"} {
		if why := Refusal("reference-transaction", []string{state}, line("refs/heads/main")); why != "" {
			t.Errorf("the state %s is refused: %s", state, why)
		}
	}

	t.Setenv(BranchEnv, "borg/x")
	if why := Refusal("reference-transaction", prepared, line("refs/heads/borg/x")); why != "" {
		t.Errorf("a commit on the drone's own branch is refused: %s", why)
	}
	both := append(line("refs/heads/borg/x"), line("refs/heads/main")...)
	if why := Refusal("reference-transaction", prepared, both); !strings.Contains(why, "main") || !strings.Contains(why, "borg/x") {
		t.Errorf("a change to another branch: %q", why)
	}

	// Packing refs writes a branch's commit into packed-refs and deletes
	// the file that held it: the branch stays where it is.
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	const zero = "0000000000000000000000000000000000000000"
	tip := git("rev-parse", "refs/heads/main")
	update := func(old, new string) []byte { return []byte(old + " " + new + " refs/heads/main\n") }
	if why := Refusal("reference-transaction", prepared, update(zero, tip)); why != "" {
		t.Errorf("writing a branch's own commit is refused: %s", why)
	}
	for name, input := range map[string][]byte{
		"deleting a branch":             update(zero, zero),
		"deleting a branch at a commit": update(tip, zero),
	} {
		if why := Refusal("reference-transaction", prepared, input); why == "" {
			t.Errorf("%s is not refused", name)
		}
	}
	git("pack-refs", "--all")
	if why := Refusal("reference-transaction", prepared, update(tip, zero)); why != "" {
		t.Errorf("deleting the file of a packed branch is refused: %s", why)
	}
	if why := Refusal("reference-transaction", prepared, update(zero, zero)); why == "" {
		t.Error("deleting a packed branch is not refused")
	}

	// A repository the drone does not work in is its own business.
	t.Chdir(scratch)
	if why := Refusal("reference-transaction", prepared, line("refs/heads/main")); why != "" {
		t.Errorf("a commit in another repository is refused: %s", why)
	}
	if Refusal("pre-push", nil, nil) == "" {
		t.Error("a push from another repository is not refused")
	}
}

func TestOwn(t *testing.T) {
	work := repo(t)
	t.Chdir(work)
	hooks := filepath.Join(t.TempDir(), "githooks")
	if err := Write(hooks, "borg"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(HooksEnv, hooks)
	for k, v := range Env(os.Environ()) {
		t.Setenv(k, v)
	}
	if got := Own("pre-commit"); got != "" {
		t.Errorf("Own = %q for a repository without the hook", got)
	}
	own := filepath.Join(work, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Own("pre-commit"); got != "" {
		t.Errorf("Own = %q for a hook that cannot be run", got)
	}
	os.Chmod(own, 0o755)
	if got := Own("pre-commit"); got != own {
		t.Errorf("Own = %q, want %q", got, own)
	}
	// A hooks directory the repository names itself.
	custom := filepath.Join(work, ".husky")
	os.MkdirAll(custom, 0o755)
	os.WriteFile(filepath.Join(custom, "pre-commit"), []byte("#!/bin/sh\n"), 0o755)
	if out, err := exec.Command("git", "-C", work, "config", "core.hooksPath", ".husky").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := Own("pre-commit"); got != filepath.Join(custom, "pre-commit") {
		t.Errorf("Own = %q, want the hook in .husky", got)
	}
}
