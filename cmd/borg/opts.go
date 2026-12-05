package main

import (
	"fmt"
	"io"
	"strings"
)

// opts parses a subcommand's arguments. Flags may come before, between or
// after the other arguments. An argument that contains white space is a flag
// only as NAME=VALUE of a flag that takes a value, so free text may begin
// with a hyphen.
type opts struct {
	strings map[string]*string
	lists   map[string]*[]string
	bools   map[string]*bool
}

func newOpts() *opts {
	return &opts{strings: map[string]*string{}, lists: map[string]*[]string{}, bools: map[string]*bool{}}
}

// list declares a flag that takes a value and may be given several times.
func (o *opts) list(names ...string) *[]string {
	v := new([]string)
	for _, n := range names {
		o.lists[n] = v
	}
	return v
}

// str declares a flag that takes a value, under one or more names.
func (o *opts) str(names ...string) *string {
	v := new(string)
	for _, n := range names {
		o.strings[n] = v
	}
	return v
}

// flag declares a flag that takes no value.
func (o *opts) flag(names ...string) *bool {
	v := new(bool)
	for _, n := range names {
		o.bools[n] = v
	}
	return v
}

// parse returns the arguments that are not flags.
func (o *opts) parse(args []string) ([]string, error) {
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(rest, args[i+1:]...), nil
		}
		if len(arg) < 2 || arg[0] != '-' {
			rest = append(rest, arg)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		s, one := o.strings[name]
		l, many := o.lists[name]
		if strings.ContainsAny(arg, " \t\n") && !(hasValue && (one || many)) {
			rest = append(rest, arg)
			continue
		}
		if b, ok := o.bools[name]; ok && !hasValue {
			*b = true
			continue
		}
		if !one && !many {
			return nil, fmt.Errorf("unknown flag %s", arg)
		}
		if !hasValue {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag %s needs a value", arg)
			}
			i++
			value = args[i]
		}
		if many {
			*l = append(*l, value)
		} else {
			*s = value
		}
	}
	return rest, nil
}

// textFrom returns free text given as arguments, or read from stdin when
// there are none or the only one is "-".
func textFrom(args []string, stdin io.Reader) (string, error) {
	if len(args) == 0 || (len(args) == 1 && args[0] == "-") {
		b, err := io.ReadAll(stdin)
		return strings.TrimSpace(string(b)), err
	}
	return strings.TrimSpace(strings.Join(args, " ")), nil
}
