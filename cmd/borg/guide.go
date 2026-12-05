package main

import "fmt"

// The first words of the directives that `borg cube init` and
// `borg area add` start, as the Queen would say them to the drone herself.

// cubeGuide returns the words for the drone that helps the Queen set up the
// cube she has just made, whose directives start in dir.
func cubeGuide(cube, dir string) string {
	return fmt.Sprintf(`I have just made this cube, %[1]s, and I am new to borg. Help me set it up. Go through the steps below with me, here in your terminal, one at a time, and say in a sentence what each one is for.

1. Look around %[2]s: what is in it, and which folders are projects of their own, such as a git repository or a folder with a build file. Look only as deep as it takes to say what each one is.
2. Show me what you found as a short list, with the name you suggest for each, and ask which of them become areas. Say in two sentences what an area is for.
3. For each one I pick, look closely enough to describe it, then propose it with `+"`borg act area`"+`: one line that says what it holds, its directory, and the rules a drone needs there, such as how it is built and tested. Take the rules from the project's own files and from what I tell you.
4. Ask me once what drones in these areas may do without asking me, such as commit or run the tests. Put a `+"`--grant`"+` in a proposal only for what I agreed to.
5. Tell me that the proposals wait in my inbox and how I answer them: `+"`borg inbox`"+` lists them, `+"`borg inbox N`"+` shows one in full, and `+"`borg answer N M… accept`"+` accepts several at once. In Emacs, `+"`M-x borg-inbox`"+` shows them. Then end your turn: you are told what I answered.
6. For each area that exists then, enter what you found out about it that will hold, one fact to an entry, with `+"`borg learn`"+`.
7. Last, tell me in a few lines what is there now and how I go on: `+"`borg new`"+` from inside a project starts a drone of its area, and from anywhere else one that starts here; `+"`borg area add`"+` in a project proposes an area for it. Name what this did not set up, and that the README describes it: what my drones run on, which `+"`borg setup`"+` writes and checks, and drones on other machines. Then report.`, cube, dir)
}

// areaGuide returns the words for the drone that proposes an area for dir.
func areaGuide(dir string) string {
	return fmt.Sprintf(`I want %s to be an area of this cube. Look at it: what it is, how it is built and tested, and what a drone must know before it changes anything here. Then propose the area with `+"`borg act area`"+`, without asking me first: a short name, one line that says what it holds, this directory as its project, and the rules. Suggest a grant only where the work plainly needs one. Tell me in a few lines what you proposed, and that it waits in my inbox. Once I have accepted it, enter what you found out that will hold, one fact to an entry, with `+"`borg learn`"+`, and report.`, dir)
}
