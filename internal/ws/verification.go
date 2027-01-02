package ws

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/d1ys3nk0/ws/internal/verify"
)

// VerificationContext resolves policy and the complete registry at the verified worktree.
func (e *Engine) VerificationContext(cwd, only, except string) (string, []verify.Manifest, []verify.Target, []verify.Target, []verify.Exception, error) {
	root := e.Root
	managed, inManaged, err := e.changeAt(cwd)
	if err != nil {
		return "", nil, nil, nil, nil, err
	}
	if inManaged {
		root = managed.Workspace
	}
	cfg, err := readConfig(root)
	if err != nil {
		return "", nil, nil, nil, nil, err
	}
	if len(cfg.Rules) == 0 {
		return "", nil, nil, nil, nil, fmt.Errorf("no rule sets configured in workspace.yml; add rules before running ws verify")
	}
	refs := make([]verify.ManifestRef, 0, len(cfg.Rules))
	for _, r := range cfg.Rules {
		p := r.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		refs = append(refs, verify.ManifestRef{Name: r.Name, Path: p})
	}
	manifests, err := verify.LoadManifests(refs)
	if err != nil {
		return "", nil, nil, nil, nil, err
	}
	selections := map[string]bool{}
	exclusions := map[string]bool{}
	names := map[string]bool{}
	for _, r := range cfg.Children {
		names[r.Name] = true
	}
	for _, pair := range []struct {
		s string
		m map[string]bool
	}{{only, selections}, {except, exclusions}} {
		if pair.s != "" {
			for _, n := range strings.Split(pair.s, ",") {
				if !names[n] || pair.m[n] {
					return "", nil, nil, nil, nil, fmt.Errorf("unknown or duplicate repository %q", n)
				}
				pair.m[n] = true
			}
		}
	}
	states := map[string]RepoState{}
	if inManaged {
		for _, r := range managed.Repositories {
			states[r.Repository.Name] = r
			if r.Repository.Name != "root" && !names[r.Repository.Name] {
				return "", nil, nil, nil, nil, fmt.Errorf("selected repository %s is missing from worktree registry", r.Repository.Name)
			}
		}
	}
	available := func(p string) bool {
		top, err := git(p, "rev-parse", "--show-toplevel")
		if err != nil {
			return false
		}
		actual, err := filepath.EvalSymlinks(p)
		if err != nil {
			return false
		}
		found, err := filepath.EvalSymlinks(top)
		return err == nil && actual == found && actual == filepath.Clean(p)
	}
	rootAvailable := available(root)
	if inManaged {
		state, ok := states["root"]
		rootAvailable = rootAvailable && ok && !state.Removed && e.owned(managed, &state) == nil
	}
	rootTarget := verify.Target{Name: "root", Path: root, RelativePath: ".", Root: true, Available: rootAvailable}
	if !inManaged {
		rootTarget.Boundaries = append(rootTarget.Boundaries, worktreeDirectory)
	}
	for _, r := range cfg.Children {
		rootTarget.Boundaries = append(rootTarget.Boundaries, filepath.ToSlash(r.Path))
	}
	registry := []verify.Target{rootTarget}
	selected := []verify.Target{rootTarget}
	for _, r := range cfg.Children {
		target := verify.Target{Name: r.Name, Path: filepath.Join(root, r.Path), RelativePath: filepath.ToSlash(r.Path)}
		chosen := (only == "" || selections[r.Name]) && !exclusions[r.Name]
		if inManaged {
			state, ok := states[r.Name]
			if !ok {
				if only == "" {
					chosen = false
				}
			} else {
				target.Path = state.Path
				target.Available = !state.Removed && state.Owned && available(state.Path) && filepath.Clean(state.Path) == filepath.Clean(filepath.Join(root, r.Path))
				if chosen && target.Available {
					if e.owned(managed, &state) != nil {
						target.Available = false
					}
				}
			}
		} else {
			target.Available = available(target.Path)
		}
		registry = append(registry, target)
		if chosen {
			selected = append(selected, target)
		}
	}
	exceptions := make([]verify.Exception, 0, len(cfg.Exceptions))
	for _, x := range cfg.Exceptions {
		exceptions = append(exceptions, verify.Exception{Code: x.Code, Path: x.Path, Reason: x.Reason})
	}
	return root, manifests, registry, selected, exceptions, nil
}
