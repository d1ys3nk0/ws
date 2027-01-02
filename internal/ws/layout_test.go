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

func TestReservedLayoutRejectsIncomingCanonicalTree(t *testing.T) {
	for _, tt := range []struct {
		name, path string
		ffOnly     bool
	}{
		{name: "fast-forward", path: ".wt/keep/local.txt", ffOnly: true},
		{name: "rebase", path: ".WT"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := fixture(t, 0)
			active, err := e.Create("keep")
			if err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(active.Workspace, "local.txt")
			put(t, sentinel, "my uncommitted changes")
			remote := mustGit(t, e.Root, "remote", "get-url", "origin")
			seed := filepath.Join(t.TempDir(), "seed")
			mustGit(t, e.Root, "clone", remote, seed)
			incoming := filepath.Join(seed, tt.path)
			if err := os.MkdirAll(filepath.Dir(incoming), 0755); err != nil {
				t.Fatal(err)
			}
			commitFile(t, seed, tt.path, "incoming file")
			mustGit(t, seed, "push", "origin", "main")
			before := mustGit(t, e.Root, "rev-parse", "HEAD")
			var rows []PullRepositoryResult
			if tt.ffOnly {
				rows, err = e.PullFastForward()
			} else {
				rows, err = e.Pull()
			}
			if err == nil || len(rows) != 1 || rows[0].Code != "reserved_worktree_path" {
				t.Fatalf("canonical pull did not reject reserved path: %+v, %v", rows, err)
			}
			if after := mustGit(t, e.Root, "rev-parse", "HEAD"); after != before {
				t.Fatalf("canonical checkout advanced to %s, expected %s", after, before)
			}
			got, err := os.ReadFile(sentinel)
			if err != nil || string(got) != "my uncommitted changes" {
				t.Fatalf("uncommitted changes in another workspace were modified: %q, %v", got, err)
			}
		})
	}
}

func TestReservedLayoutRejectsReplayingLocalWorktreePath(t *testing.T) {
	e := fixture(t, 0)
	active, err := e.Create("keep-rebase")
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(active.Workspace, "local.txt")
	put(t, sentinel, "my uncommitted changes")
	remote := mustGit(t, e.Root, "remote", "get-url", "origin")
	seed := filepath.Join(t.TempDir(), "seed")
	mustGit(t, e.Root, "clone", remote, seed)
	path := ".wt/keep-rebase/local.txt"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(seed, path)), 0755); err != nil {
		t.Fatal(err)
	}
	commitFile(t, seed, path, "replayed file")
	mustGit(t, seed, "rm", "--", path)
	mustGit(t, seed, "commit", "-m", "remove file before synchronization")
	commitFile(t, seed, "local.txt", "local trunk changes")
	mustGit(t, e.Root, "fetch", seed, "main")
	mustGit(t, e.Root, "merge", "--ff-only", "FETCH_HEAD")
	before := mustGit(t, e.Root, "rev-parse", "HEAD")

	upstream := filepath.Join(t.TempDir(), "upstream")
	mustGit(t, e.Root, "clone", remote, upstream)
	commitFile(t, upstream, "upstream.txt", "incoming trunk changes")
	mustGit(t, upstream, "push", "origin", "main")

	rows, err := e.Pull()
	if err == nil || len(rows) != 1 || rows[0].Code != "reserved_worktree_path" {
		t.Fatalf("pull accepted a replay touching a managed checkout: %+v, %v", rows, err)
	}
	if after := mustGit(t, e.Root, "rev-parse", "HEAD"); after != before {
		t.Fatalf("refused rebase changed canonical HEAD to %s, expected %s", after, before)
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "my uncommitted changes" {
		t.Fatalf("refused rebase changed managed worktree: %q, %v", got, err)
	}
}

func TestReservedLayoutRejectsManagedIntegrationTree(t *testing.T) {
	e := fixture(t, 1)
	active, err := e.Create("protect")
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(active.Workspace, "local.txt")
	put(t, sentinel, "precious")
	incoming, err := e.Create("incoming")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, incoming.Repositories[1].Path, "feature.txt", "independent child change")
	path := ".wt/protect/local.txt"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(incoming.Workspace, path)), 0755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(incoming.Workspace, path), "overwrite attempt")
	mustGit(t, incoming.Workspace, "add", "-f", "--", path)
	mustGit(t, incoming.Workspace, "commit", "-m", "commit reserved file")
	beforeRoot := mustGit(t, e.Root, "rev-parse", "HEAD")
	beforeChild := mustGit(t, incoming.Repositories[1].Origin, "rev-parse", "HEAD")
	plan := e.Plan("merge", incoming)
	if plan.BlockerCode != "reserved_worktree_path" {
		t.Errorf("merge plan missed reserved path: %+v", plan)
	}
	var typed *Error
	if err := e.Merge(incoming); !errors.As(err, &typed) || typed.Code != "reserved_worktree_path" {
		t.Errorf("integration did not reject reserved path: %v", err)
	}
	if incoming.State != StateReady ||
		mustGit(t, e.Root, "rev-parse", "HEAD") != beforeRoot ||
		mustGit(t, incoming.Repositories[1].Origin, "rev-parse", "HEAD") != beforeChild {
		t.Fatal("blocked integration changed lifecycle or canonical trunks")
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "precious" {
		t.Fatalf("blocked integration changed active worktree contents: %q, %v", got, err)
	}
}
