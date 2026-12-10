package vinculum

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
		if c.drone.Question == 0 && d.ID == c.drone.Directive {
			closes := "the Queen's accepting it closes the directive"
			if d.Parent != "" {
				closes = "your asker closes the directive"
			}
			return api.Text{}, errorf(http.StatusForbidden, "%s is your own directive: report with `borg report`, and %s", d.ID, closes)
		}
		if c.drone.Question != 0 || d.Parent != c.drone.Directive {
			return api.Text{}, errorf(http.StatusForbidden,
				"%s is not a directive you requested: you close your own requests, and the Queen closes yours", d.ID)
		}
		if req.NoTeardown {
			return api.Text{}, errorf(http.StatusForbidden,
				"removing a worktree without the teardown command of its area is the Queen's: `borg close --no-teardown %s`", d.ID)
		}
		by = c.drone.Designation
	} else if err := c.queen(); err != nil {
		return api.Text{}, err
	}
	return s.closeTree(ctx, d.ID, by, nil, "", req.NoTeardown)
}

// closeTree closes a directive and everything requested under it, when all
// of it can be torn down. result is the item of the directive's result when
// the Queen closes by accepting it, with her answer. noTeardown removes the
// worktrees without the teardown commands of their areas.
func (s *Server) closeTree(ctx context.Context, id, by string, result *store.Item, answer string, noTeardown bool) (api.Text, error) {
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
	text, err := s.teardown(ctx, tree, by, noTeardown)
	if err != nil && result != nil {
		err = fmt.Errorf("the result is accepted, but closing did not get through; `borg close %s` tries again: %w", d.ID, err)
	}
	return text, err
}

// closable returns a directive and everything requested under it that is not
// closed yet, the deepest first, when all of it can be torn down: no request
// under it is still at work, no approval waits for the Queen, no worktree is
// still being set up, and every worktree's work has landed.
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
		s.setupMu.Lock()
		_, settingUp := s.settingUp[x.ID]
		s.setupMu.Unlock()
		if settingUp {
			return nil, errorf(http.StatusConflict,
				"the setup command of the area %s still runs in the worktree of %s: close it when that has ended", x.Area, x.ID)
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
	m := s.site(d.Host)
	if there, err := m.exists(from); err != nil {
		return err
	} else if !there {
		return nil // nothing is left to compare with, or to remove from
	}
	const kept = "Nothing is torn down while work has not landed."
	target, _ := m.git(from, "rev-parse", "--abbrev-ref", "HEAD")
	tree, err := m.exists(d.Dir)
	if err != nil {
		return err
	}
	if tree {
		left, err := m.uncommitted(d.Dir)
		if err != nil {
			return err
		}
		if left != "" {
			return errorf(http.StatusConflict, "%s has work that is not committed, in %s:\n%s\n%s", d.ID, d.Dir, left, kept)
		}
	}
	branch := "refs/heads/" + d.Branch
	if has, err := m.gitOK(from, "rev-parse", "--verify", "-q", branch); err != nil {
		return err
	} else if has {
		if there, err := m.gitOK(from, "merge-base", "--is-ancestor", branch, "HEAD"); err != nil {
			return err
		} else if !there {
			return errorf(http.StatusConflict,
				"the branch %s of %s has not landed on %s, in %s: merge it there, or have it landed with `borg act land`. %s",
				d.Branch, d.ID, target, from, kept)
		}
	}
	// Commits made with no branch checked out would go with the worktree.
	if tree {
		at, err := m.git(d.Dir, "rev-parse", "--verify", "-q", "HEAD")
		if exit := (*exited)(nil); err != nil && !errors.As(err, &exit) {
			return err
		} else if err == nil {
			if there, err := m.gitOK(from, "merge-base", "--is-ancestor", at, "HEAD"); err != nil {
				return err
			} else if !there {
				return errorf(http.StatusConflict,
					"the worktree of %s, %s, is at the commit %s, which is on no branch that has landed on %s: "+
						"put it on %s and have that landed. %s", d.ID, d.Dir, at[:min(len(at), 10)], target, d.Branch, kept)
			}
		}
	}
	return nil
}

// teardown closes directives in the order given: it ends their drones,
// removes their worktrees and branches, each after the teardown command of
// its area unless noTeardown is set, and closes what is left of them in the
// inbox. It runs with s.bodies held, after closable.
func (s *Server) teardown(ctx context.Context, tree []home.Directive, by string, noTeardown bool) (api.Text, error) {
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
				if err := s.rex(dr.Host).Close(ctx, dr.RexSession, dr.RexBlock); err != nil {
					return api.Text{}, fmt.Errorf("close the terminal of %s: %w", dr.Designation, err)
				}
			}
			s.end(dr, "its directive is closed")
			ended++
		}
		if d.Branch != "" && d.From != "" {
			if !noTeardown {
				if err := s.tearDown(d); err != nil {
					return api.Text{}, fmt.Errorf("%s is not closed: %w", d.ID, err)
				}
			}
			gone, err := s.site(d.Host).removeWorktree(d)
			if err != nil {
				return api.Text{}, fmt.Errorf("%s is not closed: %w", d.ID, err)
			}
			if gone {
				removed++
			}
		}
		s.drop(d.ID, "", "its directive is closed",
			store.ItemQuestion, store.ItemResult, store.ItemStuck, store.ItemBlocked, store.ItemGone, store.ItemTurn, store.ItemPlan)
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
func (m site) removeWorktree(d home.Directive) (bool, error) {
	from := d.From
	if there, err := m.exists(from); err != nil || !there {
		return false, err
	}
	gone := false
	if there, err := m.exists(d.Dir); err != nil {
		return false, err
	} else if there {
		root, err := m.git(d.Dir, "rev-parse", "--show-toplevel")
		if err != nil {
			return false, err
		}
		if _, err := m.git(from, "worktree", "remove", root); err != nil {
			return false, err
		}
		gone = true
	}
	_, _ = m.git(from, "worktree", "prune")
	if has, err := m.gitOK(from, "rev-parse", "--verify", "-q", "refs/heads/"+d.Branch); err != nil {
		return gone, err
	} else if has {
		if _, err := m.git(from, "branch", "-q", "-d", d.Branch); err != nil {
			return gone, err
		}
	}
	return gone, nil
}
