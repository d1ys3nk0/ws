package ws

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestManagedLayoutUsesCanonicalWorktreeDirectory(t *testing.T) {
	e := fixture(t, 2)
	m, err := e.CreateSelected("270102143025-improve-auth", "repo0", "")
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(e.Root, ".wt", "270102143025-improve-auth")
	if m.Workspace != expected || m.Repositories[1].Path != filepath.Join(expected, "repo0") {
		t.Fatalf("unexpected workspace location: %+v", m)
	}
	if status := mustGit(t, e.Root, "status", "--porcelain"); status != "" {
		t.Fatalf("creation dirtied canonical root: %s", status)
	}
	child := filepath.Join(expected, "repo0")
	fromChild, err := Open(child, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	branchName := "feature/nested"
	second, err := fromChild.Create(branchName)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(second.Workspace) != filepath.Dir(expected) || second.Name != branchName {
		t.Fatalf("nested invocation lost canonical layout or branch: %+v", second)
	}
	for _, selector := range []string{m.WorkspaceID, m.Workspace} {
		got, err := e.Path(selector, e.Root, false)
		if err != nil || got != expected {
			t.Fatalf("resolve %q = %s, %v", selector, got, err)
		}
	}
	report, err := e.Check()
	if err != nil || !report.Clean {
		t.Fatalf("overlapping worktrees must be recognized: %+v, %v", report, err)
	}
}

func TestManagedLayoutRejectsUnsafePaths(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		e := fixture(t, 0)
		target := t.TempDir()
		if err := os.Symlink(target, filepath.Join(e.Root, ".wt")); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Create("escape"); err == nil {
			t.Fatal("creation accepted a symlinked worktree directory")
		}
	})
	t.Run("existing destination", func(t *testing.T) {
		e := fixture(t, 0)
		path := filepath.Join(e.Root, ".wt", "collision")
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Create("collision"); err == nil {
			t.Fatal("creation reused an existing directory")
		}
	})
	t.Run("branch namespace collision", func(t *testing.T) {
		e := fixture(t, 0)
		mustGit(t, e.Root, "branch", "feature")
		plan, err := e.CreatePlan("feature/name")
		if err != nil || len(plan.Blockers) == 0 {
			t.Fatalf("preview missed the branch namespace collision: %+v, %v", plan, err)
		}
		if _, err := e.Create("feature/name"); err == nil {
			t.Fatal("creation accepted a branch with a conflicting ref namespace")
		}
	})
	t.Run("invalid branch", func(t *testing.T) {
		e := fixture(t, 0)
		if _, err := e.Create("../escape"); err == nil {
			t.Fatal("creation accepted path traversal")
		}
	})
}

func TestManagedLayoutAutomaticName(t *testing.T) {
	e := fixture(t, 0)
	var previous string
	for range 2 {
		m, err := e.Create("")
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile("^[0-9]{12}-[a-z0-9-]+$").MatchString(m.Name) || m.Name == previous {
			t.Fatalf("invalid or reused generated name %q", m.Name)
		}
		previous = m.Name
	}
}

func TestManagedLayoutRootOnlyAndIdempotentExpansion(t *testing.T) {
	e := fixture(t, 2)
	e.RootOnly = true
	m, err := e.Create("root-only")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Repositories) != 1 {
		t.Fatalf("root-only created children: %+v", m.Repositories)
	}
	put(t, filepath.Join(m.Workspace, "local.txt"), "preserve this work")
	if err := e.Add(m, "repo0"); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(m.Workspace, "repo0")
	revision := mustGit(t, child, "rev-parse", "HEAD")
	if err := e.Add(m, "repo0"); err != nil {
		t.Fatal(err)
	}
	if len(m.Repositories) != 2 || mustGit(t, child, "rev-parse", "HEAD") != revision || !strings.Contains(mustGit(t, m.Workspace, "status", "--porcelain"), "?? local.txt") {
		t.Fatalf("expansion failed to preserve workspace contents: %+v", m.Repositories)
	}
}

func TestManagedLayoutExpectedBaselines(t *testing.T) {
	e := fixture(t, 2)
	old := mustGit(t, e.Root, "rev-parse", "HEAD")
	commitFile(t, e.Root, "advanced.txt", "advance")
	e.Expected = map[string]string{"root": old}
	assertConflict := func(err error, repository string) {
		t.Helper()
		var result *Error
		if !errors.As(err, &result) || result.Code != "baseline_conflict" || result.Repository != repository {
			t.Fatalf("wanted baseline conflict for %s, got %v", repository, err)
		}
	}
	_, err := e.Create("stale")
	assertConflict(err, "root")
	_, err = e.CreatePlan("stale")
	assertConflict(err, "root")
	if _, err = os.Lstat(filepath.Join(e.Root, ".wt")); !os.IsNotExist(err) {
		t.Fatalf("failed creation left a worktree directory: %v", err)
	}
	e.Expected = map[string]string{
		"root":  mustGit(t, e.Root, "rev-parse", "HEAD"),
		"repo0": mustGit(t, filepath.Join(e.Root, "repo0"), "rev-parse", "HEAD"),
	}
	m, err := e.CreateSelected("accepted", "repo0", "")
	if err != nil {
		t.Fatal(err)
	}
	assertConflict(e.Add(m, "repo1"), "repo1")
	e.Expected["repo1"] = old
	assertConflict(e.Add(m, "repo1"), "repo1")
	if plan := e.AddPlan(m, "repo1"); plan.BlockerCode != "baseline_conflict" {
		t.Fatalf("add preview lost baseline conflict: %+v", plan)
	}
	if len(m.Repositories) != 2 {
		t.Fatalf("failed expansion changed selection: %+v", m.Repositories)
	}
}

func TestManagedLayoutReadsLegacySiblingAndReusesFinalizedName(t *testing.T) {
	e := fixture(t, 0)
	legacy, err := e.Create("legacy")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(e.Root), filepath.Base(e.Root)+"."+legacy.WorkspaceID)
	mustGit(t, e.Root, "worktree", "move", legacy.Workspace, path)
	legacy.Workspace, legacy.Repositories[0].Path = path, path
	if err := e.store.save(legacy); err != nil {
		t.Fatal(err)
	}
	if got, err := e.Path(path, e.Root, false); got != path || err != nil {
		t.Fatalf("legacy sibling path did not resolve: %s, %v", got, err)
	}
	report, err := e.Check()
	if err != nil || !report.Clean {
		t.Fatalf("legacy sibling was reported as unmanaged: %+v, %v", report, err)
	}
	first, err := e.Create("reused")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Drop(first); err != nil {
		t.Fatal(err)
	}
	current, err := e.Create("reused")
	if err != nil {
		t.Fatal(err)
	}
	picked, err := e.Select(first.Workspace, e.Root)
	if err != nil || picked.WorkspaceID != current.WorkspaceID || current.WorkspaceID == first.WorkspaceID {
		t.Fatalf("path failed to resolve to current workspace: %+v, %v", picked, err)
	}
}

func TestManagedLayoutExternalRootExpansionPreservesWork(t *testing.T) {
	e := fixture(t, 1)
	external := filepath.Join(filepath.Dir(e.Root), "outside")
	mustGit(t, e.Root, "worktree", "add", "--detach", external, "HEAD")
	e.RootOnly = true
	plan, err := e.CreateExistingPlan("external", external, "", "")
	if err != nil || len(plan.Blockers) != 0 || plan.Workspace != external {
		t.Fatalf("unexpected external root plan: %+v, %v", plan, err)
	}
	if _, err := branch(external); err == nil {
		t.Fatal("preview changed detached external root")
	}
	m, err := e.CreateExisting("external", external, "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, external, "feature.txt", "local commit")
	before := mustGit(t, external, "rev-parse", "HEAD")
	commitFile(t, e.Root, "parallel.txt", "canonical commit")
	put(t, filepath.Join(external, "local.txt"), "untracked work")
	if err := e.Add(m, "repo0"); err != nil {
		t.Fatal(err)
	}
	if after := mustGit(t, external, "rev-parse", "HEAD"); after != before {
		t.Fatalf("expansion changed external HEAD from %s to %s", before, after)
	}
	if content, err := os.ReadFile(filepath.Join(external, "local.txt")); err != nil || string(content) != "untracked work" {
		t.Fatalf("expansion changed external files: %q, %v", content, err)
	}
}
