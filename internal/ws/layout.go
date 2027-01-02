package ws

import (
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

const worktreeDirectory = ".wt"

var literalWorkspaceDirectory = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,119}$`)
var windowsDeviceName = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)

func managedWorkspacePath(root, name string) string {
	stem, _, _ := strings.Cut(name, ".")
	component := name
	if !literalWorkspaceDirectory.MatchString(name) || windowsDeviceName.MatchString(stem) {
		component = fmt.Sprintf(".branch-%x", sha256.Sum256([]byte(name)))
	}
	return filepath.Join(root, worktreeDirectory, component)
}

func managedWorkspaceMatches(root, id, name, path string) bool {
	return isChangeWorkspace(root, id, path) || path == managedWorkspacePath(root, name)
}

func validateReservedWorktreeTree(path, revision string) error {
	entries, err := gitRaw(path, "ls-tree", "--name-only", "-z", revision, "--")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(entries, "\x00") {
		if strings.EqualFold(entry, worktreeDirectory) {
			return failure("reserved_worktree_path", "root", fmt.Errorf("revision %s contains tracked paths in reserved managed worktree directory %s/", abbreviateRevision(revision), worktreeDirectory))
		}
	}
	return nil
}

func validateReservedIntegration(root *RepoState) error {
	if root.Intent == IntentMerge && root.MergeCommit != "" {
		if err := validateReservedWorktreeTree(root.Origin, root.MergeCommit); err != nil {
			return err
		}
	}
	return validateReservedWorktreeTree(root.Path, "HEAD")
}

func validateReservedWorktreeReplay(path, local, remote string) error {
	commit, err := git(path, "rev-list", "--full-history", "--max-count=1", remote+".."+local, "--", ":(icase,literal)"+worktreeDirectory)
	if err != nil {
		return err
	}
	if commit != "" {
		return failure("reserved_worktree_path", "root", fmt.Errorf("rebasing would replay local commit %s touching reserved managed worktree directory %s/", abbreviateRevision(commit), worktreeDirectory))
	}
	return nil
}

func (e *Engine) inspectWorktreeDirectory() error {
	path := filepath.Join(e.Root, worktreeDirectory)
	info, err := os.Lstat(path)
	if err == nil && !info.IsDir() {
		return fmt.Errorf("managed worktree container must be a real directory: %s", path)
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	tracked, err := gitRaw(e.Root, "ls-files", "-z", "--", ":(icase,literal)"+worktreeDirectory)
	if err != nil {
		return err
	}
	if tracked != "" {
		return failure("reserved_worktree_path", "root", fmt.Errorf("managed worktree container contains tracked Git paths: %s", path))
	}
	return nil
}

// prepareWorktreeDirectory changes Git-local metadata only. Git tracks neither
// the workspace checkouts nor the exclusion itself.
func (e *Engine) prepareWorktreeDirectory() error {
	if err := e.inspectWorktreeDirectory(); err != nil {
		return err
	}
	common := filepath.Dir(e.store.dir)
	info := filepath.Join(common, "info")
	if err := os.Mkdir(info, 0755); err != nil && !os.IsExist(err) {
		return err
	}
	if state, err := os.Lstat(info); err != nil || !state.IsDir() {
		return fmt.Errorf("Git info directory must be a real directory: %s", info)
	}
	exclude := filepath.Join(info, "exclude")
	file, err := os.OpenFile(exclude, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0644)
	if err != nil {
		return err
	}
	defer file.Close()
	if state, err := file.Stat(); err != nil || !state.Mode().IsRegular() {
		return fmt.Errorf("Git exclude must be a regular file: %s", exclude)
	}
	// A tracked ignore rule can negate the local one. Ask Git about the
	// effective rule before making a worktree under this directory.
	if _, err := git(e.Root, "check-ignore", "--no-index", "--", worktreeDirectory+"/"); err != nil {
		if _, err = file.Seek(0, io.SeekEnd); err != nil {
			return err
		}
		if _, err = file.WriteString("\n/" + worktreeDirectory + "/\n"); err != nil {
			return err
		}
		if _, err = git(e.Root, "check-ignore", "--no-index", "--", worktreeDirectory+"/"); err != nil {
			return fmt.Errorf("Git does not ignore %s/; check overriding ignore rules: %w", worktreeDirectory, err)
		}
	}
	path := filepath.Join(e.Root, worktreeDirectory)
	if err := os.Mkdir(path, 0755); err != nil && !os.IsExist(err) {
		return err
	}
	return e.inspectWorktreeDirectory()
}

func (e *Engine) checkWorktreePath(m *Manifest, r *RepoState) error {
	if m.RootCustody == "ws" {
		if !managedWorkspaceMatches(e.Root, manifestKey(m), workspaceName(m), m.Workspace) {
			return fmt.Errorf("workspace path does not match managed ownership: %s", m.Workspace)
		}
		if m.Workspace == managedWorkspacePath(e.Root, workspaceName(m)) {
			if err := e.inspectWorktreeDirectory(); err != nil {
				return err
			}
		}
	}
	if state, err := os.Lstat(m.Workspace); err == nil && !state.IsDir() {
		return fmt.Errorf("workspace path must be a real directory: %s", m.Workspace)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if r.Repository.Name != "root" {
		if err := safePath(m.Workspace, r.Repository.Path); err != nil {
			return fmt.Errorf("repository %s: %w", r.Repository.Name, err)
		}
	}
	return nil
}

func (e *Engine) readCreateBaseline(r *RepoState) (string, error) {
	want, check := e.Expected[r.Repository.Name]
	if e.Expected != nil && !check {
		return "", missingExpectedBaseline(r.Repository.Name)
	}
	if r.ExpectedBase != "" {
		if check && want != r.ExpectedBase {
			return "", baselineConflict(r.Repository.Name, want, r.ExpectedBase)
		}
		want, check = r.ExpectedBase, true
	}
	if check {
		actual, err := git(r.Origin, "rev-parse", "--verify", "refs/heads/"+r.Repository.Trunk)
		if err != nil || want != actual {
			return "", baselineConflict(r.Repository.Name, want, actual)
		}
	}
	actual, err := localBaseline(r)
	if err != nil {
		return "", err
	}
	if check && want != actual {
		return "", baselineConflict(r.Repository.Name, want, actual)
	}
	return actual, nil
}

func missingExpectedBaseline(repository string) error {
	return failure("baseline_conflict", repository, fmt.Errorf("repository %s: expected baseline is missing", repository))
}

func baselineConflict(repository, expected, actual string) error {
	if actual == "" {
		actual = "unavailable"
	}
	return failure("baseline_conflict", repository, fmt.Errorf("repository %s: expected canonical trunk at %q, found %s", repository, expected, actual))
}

func (e *Engine) checkCreateExpectations(m *Manifest, record bool) error {
	for i := range m.Repositories {
		r := &m.Repositories[i]
		name := r.Repository.Name
		if m.State == StateExpanding && !slices.Contains(m.ExpansionAdded, name) {
			continue
		}
		want, check := e.Expected[name]
		if e.Expected != nil && !check {
			return missingExpectedBaseline(name)
		}
		if !check && r.ExpectedBase == "" {
			continue
		}
		if r.Owned {
			if check && want != r.Base {
				return baselineConflict(name, want, r.Base)
			}
			continue
		}
		actual, err := e.readCreateBaseline(r)
		if err != nil {
			return err
		}
		if record {
			r.Base, r.ExpectedBase = actual, actual
		}
	}
	return nil
}

func manifestAtPath(manifests []*Manifest, path string) *Manifest {
	var chosen *Manifest
	for _, m := range manifests {
		workspace := filepath.Clean(m.Workspace)
		if workspace == "" || path != workspace && !strings.HasPrefix(path, workspace+string(filepath.Separator)) {
			continue
		}
		if chosen == nil {
			chosen = m
			continue
		}
		active, chosenActive := m.State != StateDropped, chosen.State != StateDropped
		if active && !chosenActive || active == chosenActive && len(workspace) > len(chosen.Workspace) {
			chosen = m
		}
	}
	return chosen
}

func validateRegisteredWorktree(origin, checkout string) error {
	worktrees, err := inventoryWorktrees(origin)
	if err != nil {
		return err
	}
	for _, worktree := range worktrees {
		if worktree.Path == checkout && !worktree.Prunable {
			return nil
		}
	}
	return fmt.Errorf("checkout %s is not a registered worktree of %s", checkout, origin)
}

func checkCreateBranch(r *RepoState, name string) error {
	branches, err := inventoryBranches(r.Origin)
	if err != nil {
		return err
	}
	for _, existing := range slices.Sorted(maps.Keys(branches)) {
		if existing == name || strings.HasPrefix(existing, name+"/") || strings.HasPrefix(name, existing+"/") {
			return fmt.Errorf("repository %s: branch collision %s conflicts with %s", r.Repository.Name, name, existing)
		}
	}
	return nil
}
