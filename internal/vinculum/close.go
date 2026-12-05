package vinculum

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/store"
)

// closeDirective closes a directive and everything requested under it:
// their drones end and their worktrees are removed. The Queen closes any
// directive; a drone closes one it requested. Nothing is torn down while
// work has not landed.
func (s *Server) closeDirective(ctx context.Context, c caller, req api.CloseRequest) (api.Text, error) {
	if req.Directive == "" {
		return api.Text{}, errorf(http.StatusBadRequest, "name the directive to close")
	}
	d, err := s.Home.FindDirective(req.Directive)
	if err != nil {
		return api.Text{}, err
	}
	by := "the Queen"
	if c.drone != nil {
		if c.drone.Question != 0 || d.Parent != c.drone.Directive {
			return api.Text{}, errorf(http.StatusForbidden,
				"%s is not a directive you requested: you close your own requests, and the Queen closes yours", d.ID)
		}
		by = c.drone.Designation
	} else if err := c.queen(); err != nil {
		return api.Text{}, err
	}
	return s.closeTree(ctx, d.ID, by, nil, "")
}

// closeTree closes a directive and everything requested under it, when all
// of it can be torn down. result is the item of the directive's result when
// the Queen closes by accepting it, with her answer.
func (s *Server) closeTree(ctx context.Context, id, by string, result *store.Item, answer string) (api.Text, error) {
	s.bodies.Lock()
	defer s.bodies.Unlock()
	d, err := s.Home.Directive(id)
	if err != nil {
		return api.Text{}, err
	}
	if d.State == home.StateClosed {
		return api.Text{Text: d.ID + " is closed already."}, nil
	}
	tree, err := s.closable(d)
	if err != nil {
		return api.Text{}, err
	}
	if result != nil && !s.closeItem(*result, store.VerdictAccepted, answer) {
		return api.Text{}, errorf(http.StatusConflict, "item %d is closed", result.ID)
	}
	text, err := s.teardown(ctx, tree, by)
	if err != nil && result != nil {
		err = fmt.Errorf("the result is accepted, but closing did not get through; `borg close %s` tries again: %w", d.ID, err)
	}
	return text, err
}

// closable returns a directive and everything requested under it that is not
// closed yet, the deepest first, when all of it can be torn down: no request
// under it is still at work, no approval waits for the Queen, and every
// worktree's work has landed.
func (s *Server) closable(d home.Directive) ([]home.Directive, error) {
	all, err := s.Home.Directives()
	if err != nil {
		return nil, err
	}
	var tree []home.Directive
	var walk func(parent home.Directive) error
	walk = func(parent home.Directive) error {
		for _, child := range all {
			if child.Parent != parent.ID || child.State == home.StateClosed {
				continue
			}
			if child.State == home.StateOpen {
				return errorf(http.StatusConflict,
					"%s, requested under %s, is still open: wait for its report, or close it first", child.ID, d.ID)
			}
			if err := walk(child); err != nil {
				return err
			}
		}
		tree = append(tree, parent)
		return nil
	}
	if err := walk(d); err != nil {
		return nil, err
	}
	for _, x := range tree {
		open, err := s.Store.OpenItems(x.ID)
		if err != nil {
			return nil, err
		}
		for _, i := range open {
			if i.Kind == store.ItemApproval {
				return nil, errorf(http.StatusConflict,
					"item %d of %s waits for the Queen's answer (%s): it is accepted or refused first", i.ID, x.ID, i.Title)
			}
		}
		if err := s.landed(x); err != nil {
			return nil, err
		}
	}
	return tree, nil
}

// landed checks that a directive's worktree holds nothing that would be
// lost with it: everything is committed, and its branch is part of what is
// checked out where the worktree was taken from.
func (s *Server) landed(d home.Directive) error {
	from := d.From
	if d.Branch == "" || from == "" {
		return nil
	}
	if _, err := os.Stat(from); err != nil {
		return nil // nothing is left to compare with, or to remove from
	}
	const kept = "Nothing is torn down while work has not landed."
	target, _ := git(from, "rev-parse", "--abbrev-ref", "HEAD")
	there := func(commit string) bool {
		_, err := git(from, "merge-base", "--is-ancestor", commit, "HEAD")
		return err == nil
	}
	_, tree := os.Stat(d.Dir)
	if tree == nil {
		left, err := uncommitted(d.Dir)
		if err != nil {
			return err
		}
		if left != "" {
			return errorf(http.StatusConflict, "%s has work that is not committed, in %s:\n%s\n%s", d.ID, d.Dir, left, kept)
		}
	}
	branch := "refs/heads/" + d.Branch
	if _, err := git(from, "rev-parse", "--verify", "-q", branch); err == nil && !there(branch) {
		return errorf(http.StatusConflict,
			"the branch %s of %s has not landed on %s, in %s: merge it there, or have it landed with `borg act land`. %s",
			d.Branch, d.ID, target, from, kept)
	}
	// Commits made with no branch checked out would go with the worktree.
	if tree == nil {
		if at, err := git(d.Dir, "rev-parse", "--verify", "-q", "HEAD"); err == nil && !there(at) {
			return errorf(http.StatusConflict,
				"the worktree of %s, %s, is at the commit %s, which is on no branch that has landed on %s: "+
					"put it on %s and have that landed. %s", d.ID, d.Dir, at[:min(len(at), 10)], target, d.Branch, kept)
		}
	}
	return nil
}

// teardown closes directives in the order given: it ends their drones,
// removes their worktrees and branches, and closes what is left of them in
// the inbox. It runs with s.bodies held, after closable.
func (s *Server) teardown(ctx context.Context, tree []home.Directive, by string) (api.Text, error) {
	// A drone whose tab is closed already no longer runs.
	if err := s.reconcile(ctx); err != nil {
		s.logf("reconcile: %v", err)
	}
	drones, err := s.Store.Drones(true)
	if err != nil {
		return api.Text{}, err
	}
	ended, removed := 0, 0
	for _, d := range tree {
		for _, dr := range drones {
			if dr.Directive != d.ID {
				continue
			}
			if dr.RexBlock != "" {
				if err := s.Rex.Close(ctx, dr.RexSession, dr.RexBlock); err != nil {
					return api.Text{}, fmt.Errorf("close the terminal of %s: %w", dr.Designation, err)
				}
			}
			s.end(dr, "its directive is closed")
			ended++
		}
		if d.Branch != "" && d.From != "" {
			gone, err := removeWorktree(d.From, d)
			if err != nil {
				return api.Text{}, fmt.Errorf("%s is not closed: %w", d.ID, err)
			}
			if gone {
				removed++
			}
		}
		s.drop(d.ID, "", "its directive is closed",
			store.ItemQuestion, store.ItemResult, store.ItemStuck, store.ItemBlocked)
		if err := s.Home.AppendRecord(d.ID, "vinculum", "closed", "Closed by "+by+".", s.now()); err != nil {
			return api.Text{}, err
		}
		if _, err := s.Home.UpdateDirective(d.ID, "closed", func(d *home.Directive) { d.State = home.StateClosed }); err != nil {
			return api.Text{}, err
		}
		s.mailMu.Lock()
		delete(s.wakes, d.ID)
		s.mailMu.Unlock()
		s.publish("directive.closed", d.ID, "", by)
		s.logf("%s closed by %s", d.ID, by)
	}
	top := tree[len(tree)-1]
	var b strings.Builder
	fmt.Fprintf(&b, "Closed %s", top.ID)
	if len(tree) > 1 {
		fmt.Fprintf(&b, " and the %d requested under it", len(tree)-1)
	}
	fmt.Fprintf(&b, ": %d drones ended, %d worktrees removed.", ended, removed)
	return api.Text{Text: b.String()}, nil
}

// removeWorktree removes a directive's worktree and its branch, whose work
// has landed. It reports whether there was a worktree to remove.
func removeWorktree(from string, d home.Directive) (bool, error) {
	if _, err := os.Stat(from); err != nil {
		return false, nil
	}
	gone := false
	if _, err := os.Stat(d.Dir); err == nil {
		root, err := git(d.Dir, "rev-parse", "--show-toplevel")
		if err != nil {
			return false, err
		}
		if _, err := git(from, "worktree", "remove", root); err != nil {
			return false, err
		}
		gone = true
	}
	_, _ = git(from, "worktree", "prune")
	if _, err := git(from, "rev-parse", "--verify", "-q", "refs/heads/"+d.Branch); err == nil {
		if _, err := git(from, "branch", "-q", "-d", d.Branch); err != nil {
			return gone, err
		}
	}
	return gone, nil
}
