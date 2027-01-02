package ws

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifiedWorkspaceContext(t *testing.T) {
	e := fixture(t, 2)
	inspect := func(dir, kind, id, name string) {
		t.Helper()
		nested := filepath.Join(dir, "sub", "dir")
		if err := os.MkdirAll(nested, 0755); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{dir, nested} {
			opened, err := Open(path, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			c, err := opened.Context(path)
			if err != nil || c.Context != kind || c.WorkspaceID != id || c.Repository != name || c.CanonicalRoot != e.Root || c.Head != mustGit(t, dir, "rev-parse", "HEAD") || c.Baselines["repo1"] != mustGit(t, filepath.Join(e.Root, "repo1"), "rev-parse", "main") {
				t.Fatalf("context at %s: %+v %v", path, c, err)
			}
		}
	}
	inspect(e.Root, "canonical", "", "root")
	inspect(filepath.Join(e.Root, "repo0"), "canonical", "", "repo0")
	m, err := e.CreateSelected("topic", "repo0", "")
	if err != nil {
		t.Fatal(err)
	}
	inspect(m.Workspace, "managed", m.WorkspaceID, "root")
	inspect(m.Repositories[1].Path, "managed", m.WorkspaceID, "repo0")
	nested := filepath.Join(m.Workspace, "foreign")
	mustGit(t, m.Workspace, "init", "-b", "topic", nested)
	commitFile(t, nested, "file", "foreign")
	if _, err := e.Context(nested); err == nil {
		t.Fatal("accepted foreign checkout")
	}
	mustGit(t, m.Workspace, "switch", "-c", "replacement")
	if _, err := e.Context(m.Repositories[1].Path); err == nil {
		t.Fatal("accepted mismatched root branch")
	}
}

func TestRegisteredChildWithOwnConfiguration(t *testing.T) {
	e := fixture(t, 1)
	child := filepath.Join(e.Root, "repo0")
	commitFile(t, child, "workspace.yml", "version: 1\nroot:\n  trunk: main\nchildren: []\n")
	m, err := e.Create("nested-config")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{child, m.Repositories[1].Path} {
		opened, err := Open(dir, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		c, err := opened.Context(dir)
		if err != nil || c.CanonicalRoot != e.Root || c.Repository != "repo0" || dir != child && c.WorkspaceID != m.WorkspaceID {
			t.Fatalf("%s: %+v %v", dir, c, err)
		}
	}
}

func TestSyncRechecksChildPathAfterDiscovery(t *testing.T) {
	e := fixture(t, 1)
	child := filepath.Join(e.Root, "repo0")
	moved := filepath.Join(filepath.Dir(e.Root), "moved")
	if err := os.Rename(child, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, child); err != nil {
		t.Fatal(err)
	}
	remote := e.Config.Children[0].URL
	before := mustGit(t, moved, "rev-parse", "HEAD")
	advancePullRemote(t, remote, "remote")
	if _, err := e.PullFastForward(); err == nil || mustGit(t, moved, "rev-parse", "HEAD") != before {
		t.Fatal("pulled through a replacement symlink")
	}
	if _, err := e.Push(); err == nil {
		t.Fatal("pushed through a replacement symlink")
	}
}
