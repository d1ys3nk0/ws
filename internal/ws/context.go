package ws

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CheckoutContext is a read-only observation. Baselines are keyed by configuration
// identity, including children outside the current managed selection.
type CheckoutContext struct {
	Context       string            `json:"context"`
	CanonicalRoot string            `json:"canonical_root"`
	WorkspaceID   string            `json:"workspace_id,omitempty"`
	Name          string            `json:"name,omitempty"`
	Workspace     string            `json:"workspace,omitempty"`
	State         Lifecycle         `json:"state,omitempty"`
	Repository    string            `json:"repository"`
	CanonicalPath string            `json:"canonical_path"`
	ManagedPath   string            `json:"managed_path,omitempty"`
	Trunk         string            `json:"trunk"`
	Branch        string            `json:"branch"`
	Head          string            `json:"head"`
	Selected      []string          `json:"selected"`
	Baselines     map[string]string `json:"baselines"`
}

func verifyRegistration(origin, path, ref, sha string) error {
	entries, err := inventoryWorktrees(origin)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Path == path && !entry.Prunable && entry.Branch == ref && entry.Head == sha {
			return nil
		}
	}
	return fmt.Errorf("checkout %s does not match Git worktree registration", path)
}

func (e *Engine) Context(path string) (c CheckoutContext, err error) {
	defer classify(&err, "ownership", "")
	top, err := git(path, "rev-parse", "--show-toplevel")
	if err != nil {
		return c, err
	}
	c.Head, err = head(top)
	if err != nil {
		return c, err
	}
	ref, err := git(top, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return c, err
	}
	if ref != "HEAD" {
		c.Branch = ref
	}
	c.CanonicalRoot = e.Root
	c.Context = "canonical"
	c.Baselines = map[string]string{}
	repos, err := e.orderedCanonicalTrunks()
	if err != nil {
		return c, err
	}
	if err := e.observeTrunks(&c, top, repos); err != nil {
		return c, err
	}
	if err := e.resolveManaged(&c, top); err != nil {
		return c, err
	}
	if c.Repository == "" {
		return c, fmt.Errorf("unregistered checkout %s", top)
	}
	if c.Context == "canonical" {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return c, err
		}
		actual, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return c, err
		}
		if strings.HasPrefix(actual, filepath.Join(e.Root, ".wt")+string(filepath.Separator)) {
			return c, fmt.Errorf("unregistered managed path %s", actual)
		}
		for _, item := range repos {
			c.Selected = append(c.Selected, item.repository.Name)
		}
	}
	return c, verifyRegistration(c.CanonicalPath, top, c.Branch, c.Head)
}

func (e *Engine) observeTrunks(c *CheckoutContext, top string, repos []canonicalRepository) error {
	for _, item := range repos {
		r := item.repository
		c.Baselines[r.Name] = ""
		if _, err := os.Lstat(item.path); os.IsNotExist(err) && r.Name != "root" {
			continue
		} else if err != nil {
			return err
		}
		actual, err := filepath.EvalSymlinks(item.path)
		if err != nil || actual != item.path {
			return fmt.Errorf("unsafe canonical path for %s", r.Name)
		}
		if r.Name != "root" {
			if err := validateOriginFrom(item.path, r, e.Root); err != nil {
				return err
			}
		}
		common, err := commonDir(item.path)
		if err != nil || common != filepath.Join(item.path, ".git") {
			return fmt.Errorf("invalid canonical checkout for %s", r.Name)
		}
		sha, err := git(item.path, "rev-parse", "--verify", "refs/heads/"+r.Trunk)
		if err != nil {
			return err
		}
		c.Baselines[r.Name] = sha
		if top == item.path {
			c.Repository, c.CanonicalPath, c.Trunk = r.Name, item.path, r.Trunk
		}
	}
	return nil
}

func (e *Engine) resolveManaged(c *CheckoutContext, top string) error {
	manifests, err := e.All()
	if err != nil {
		return err
	}
	for _, m := range manifests {
		if m.State == StateDropped || m.Version != 5 {
			continue
		}
		for i := range m.Repositories {
			r := &m.Repositories[i]
			if r.Path != top {
				continue
			}
			if c.Repository != "" {
				return fmt.Errorf("ambiguous workspace ownership at %s", top)
			}
			if m.RootOrigin != e.Root || m.RootCustody != m.Repositories[0].CheckoutCustody {
				return fmt.Errorf("inconsistent managed root metadata")
			}
			if err := e.ensureCurrentSelection(m); err != nil {
				return err
			}
			if !r.Owned || r.Removed {
				return fmt.Errorf("checkout is not active in %s", m.WorkspaceID)
			}
			if err := e.owned(m, r); err != nil {
				return err
			}
			if i != 0 {
				root := &m.Repositories[0]
				if !root.Owned || root.Removed {
					return fmt.Errorf("inactive managed root")
				}
				if err := e.owned(m, root); err != nil {
					return err
				}
				sha, err := head(m.Workspace)
				if err != nil {
					return err
				}
				if err := verifyRegistration(e.Root, m.Workspace, m.Name, sha); err != nil {
					return err
				}
			}
			c.Context = "managed"
			c.WorkspaceID, c.Name, c.Workspace, c.State = m.WorkspaceID, m.Name, m.Workspace, m.State
			c.Repository, c.CanonicalPath, c.ManagedPath, c.Trunk = r.Repository.Name, r.Origin, top, r.Repository.Trunk
			for _, selected := range m.Repositories {
				c.Selected = append(c.Selected, selected.Repository.Name)
			}
		}
	}
	return nil
}

// InitializeHarness handles an opt-in startup event. Only an unclaimed linked
// root may be adopted. Existing selections are never expanded by startup.
func (e *Engine) InitializeHarness(path string) error {
	root, err := workspaceRoot(path)
	if err != nil {
		return err
	}
	c, contextErr := e.Context(path)
	if root == e.Root {
		return contextErr
	}
	if contextErr == nil && c.State != StateCreating {
		return nil
	}
	return e.Mutate(func() error {
		all, err := e.All()
		if err != nil {
			return err
		}
		released := false
		for _, m := range all {
			if m.Workspace != root {
				continue
			}
			if m.State == StateDropped {
				released = true
				continue
			}
			if m.State != StateCreating {
				_, err = e.Context(path)
				return err
			}
			if err := e.ensureCurrentSelection(m); err != nil {
				return err
			}
			if m.RootOrigin != e.Root {
				return fmt.Errorf("inconsistent managed root metadata")
			}
			if _, err := e.Context(path); err != nil {
				// Detached adoption persists custody immediately before attaching a branch.
				r := m.Repositories[0]
				if m.RootCustody != "external" || r.BranchCustody != "ws" || verifyRegistration(e.Root, root, "", r.Base) != nil {
					return err
				}
			}
			return e.resumeCreate(m)
		}
		if released {
			return nil
		}
		_, err = e.CreateExisting("", root, "", "")
		return err
	})
}

// A registered child may ship its own workspace.yml. Its containing registry
// takes precedence only when the checkout and canonical paths both match.
func workspaceRoot(path string) (string, error) {
	root, err := discover(path)
	if err != nil {
		return "", err
	}
	outer, err := discover(filepath.Dir(root))
	if err != nil || outer == root {
		return root, nil
	}
	canonical, err := originRoot(outer)
	if err != nil {
		return root, nil
	}
	cfg, err := readConfig(canonical)
	if err != nil {
		return root, nil
	}
	for _, child := range cfg.Children {
		if filepath.Join(outer, child.Path) != root {
			continue
		}
		origin, err := originRoot(root)
		if err != nil || origin != filepath.Join(canonical, child.Path) {
			return "", fmt.Errorf("checkout at %s conflicts with registered repository %s", root, child.Name)
		}
		return outer, nil
	}
	return root, nil
}
