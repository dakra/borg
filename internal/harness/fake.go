package harness

// Fake is the adapter for the stand-in harness in test/fakeharness, which
// tests run in place of a coding agent. It speaks Claude Code's hook
// protocol.
type Fake struct {
	Claude
	Bin string // the fakeharness binary
}

func (Fake) SignedIn(string) []string { return nil }

func (f Fake) Argv(s Start) []string {
	argv := []string{f.Bin, "--session", s.SessionID}
	if s.CloneOf != "" {
		argv = append(argv, "--clone-of", s.CloneOf)
	}
	return append(argv, s.Prompt)
}
