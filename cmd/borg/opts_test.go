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
	if _, _, rest, err := parse("- a list item", "-k", "note"); err != nil || !slices.Equal(rest, []string{"- a list item"}) {
		t.Errorf("text that begins with a hyphen: %q %v", rest, err)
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
