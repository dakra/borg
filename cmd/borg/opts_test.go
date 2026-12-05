package main

import (
	"slices"
	"strings"
	"testing"
)

func TestOpts(t *testing.T) {
	parse := func(args ...string) (kind string, json bool, rest []string, err error) {
		o := newOpts()
		k := o.str("k", "kind")
		j := o.flag("json")
		rest, err = o.parse(args)
		return *k, *j, rest, err
	}

	kind, json, rest, err := parse("first", "-k", "decision", "second", "--json")
	if err != nil || kind != "decision" || !json || !slices.Equal(rest, []string{"first", "second"}) {
		t.Errorf("interspersed flags: %q %v %q %v", kind, json, rest, err)
	}
	if kind, _, _, err := parse("--kind=state"); err != nil || kind != "state" {
		t.Errorf("--kind=state: %q %v", kind, err)
	}
	if _, _, rest, err := parse("- a list item", "-k", "note", "-x=1 is text too"); err != nil || !slices.Equal(rest, []string{"- a list item", "-x=1 is text too"}) {
		t.Errorf("text that begins with a hyphen: %q %v", rest, err)
	}
	if kind, _, rest, err := parse("--kind=two words"); err != nil || kind != "two words" || len(rest) != 0 {
		t.Errorf("a value with white space: %q %q %v", kind, rest, err)
	}
	if _, _, rest, err := parse("--", "-k", "--json"); err != nil || !slices.Equal(rest, []string{"-k", "--json"}) {
		t.Errorf("after --: %q %v", rest, err)
	}
	if _, _, rest, err := parse("-"); err != nil || !slices.Equal(rest, []string{"-"}) {
		t.Errorf("a lone hyphen: %q %v", rest, err)
	}
	if _, _, _, err := parse("--nope"); err == nil {
		t.Error("an unknown flag was accepted")
	}
	if _, _, _, err := parse("-k"); err == nil {
		t.Error("a flag without its value was accepted")
	}

	o := newOpts()
	grants := o.list("grant", "g")
	if rest, err := o.parse([]string{"--grant", "commit", "words", "-g=run:make test", "--grant", "push"}); err != nil ||
		!slices.Equal(*grants, []string{"commit", "run:make test", "push"}) || !slices.Equal(rest, []string{"words"}) {
		t.Errorf("a flag given several times: %q %q %v", *grants, rest, err)
	}
}

func TestCommandLine(t *testing.T) {
	for want, words := range map[string][]string{
		"make test":              {"make", "test"},
		"echo one; echo two":     {"echo one; echo two"},
		"echo 'a  b' c":          {"echo", "a  b", "c"},
		`echo 'it'\''s' '$HOME'`: {"echo", "it's", "$HOME"},
		"touch ''":               {"touch", ""},
	} {
		if got := commandLine(words); got != want {
			t.Errorf("commandLine(%q) = %q, want %q", words, got, want)
		}
	}
}

func TestTextFrom(t *testing.T) {
	stdin := strings.NewReader("  from stdin\n")
	if text, _ := textFrom([]string{"two", "words"}, stdin); text != "two words" {
		t.Errorf("from arguments: %q", text)
	}
	if text, _ := textFrom([]string{"-"}, stdin); text != "from stdin" {
		t.Errorf("from stdin: %q", text)
	}
}
