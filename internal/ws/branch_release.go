package ws

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func branchReleaseRef(m *Manifest, r *RepoState) (marker, expected string, err error) {
	expected = r.Source
	if expected == "" {
		expected = r.Base
	}
	if !workspaceIDPattern.MatchString(m.WorkspaceID) || !identity.MatchString(r.Repository.Name) ||
		!validBranch(workspaceName(m)) || !objectPattern.MatchString(expected) {
		return "", "", failure("ownership", r.Repository.Name, fmt.Errorf("invalid branch release identity"))
	}
	prefix := "refs/ws/releases/" + m.WorkspaceID + "/" + r.Repository.Name + "/"
	return prefix + expected, expected, nil
}

func branchReleaseComplete(m *Manifest, r *RepoState) (bool, error) {
	if r.Intent != IntentRemove && r.Intent != IntentRelease {
		return false, nil
	}
	marker, expected, err := branchReleaseRef(m, r)
	if err != nil {
		return false, err
	}
	const format = "--format=%(refname)%00%(objectname)%00%(symref)"
	record, err := gitRaw(r.Origin, "for-each-ref", format, strings.TrimSuffix(marker, expected))
	if err != nil || record == "" {
		return false, err
	}
	tombstone, err := git(r.Origin, "hash-object", "--no-filters", "--", os.DevNull)
	if err != nil {
		return false, err
	}
	if record != marker+"\x00"+tombstone+"\x00\n" {
		return false, failure("ownership", r.Repository.Name, fmt.Errorf("repository %s: invalid branch release checkpoint", r.Repository.Name))
	}
	return true, nil
}

// Git permits update-ref to delete a checked-out branch. Check registrations
// as well as the expected object before preparing the ref transaction.
func branchRemovalRevision(m *Manifest, r *RepoState) (string, error) {
	trees, err := inventoryWorktrees(r.Origin)
	if err != nil {
		return "", err
	}
	for _, tree := range trees {
		if tree.Branch == workspaceName(m) {
			return "", failure("ownership", r.Repository.Name, fmt.Errorf("repository %s: branch is still registered at %s; inspect its worktree before cleanup", r.Repository.Name, tree.Path))
		}
	}
	_, expected, err := branchReleaseRef(m, r)
	if err != nil {
		return "", err
	}
	ref := "refs/heads/" + workspaceName(m)
	const format = "--format=%(refname)%00%(objectname)%00%(symref)"
	records, err := gitRaw(r.Origin, "for-each-ref", format, ref)
	if err != nil {
		return "", err
	}
	for record := range strings.SplitSeq(records, "\n") {
		if !strings.HasPrefix(record, ref+"\x00") {
			continue
		}
		if record != ref+"\x00"+expected+"\x00" {
			return "", failure("revision-changed", r.Repository.Name, fmt.Errorf("repository %s: branch changed before cleanup; preserve it before retry", r.Repository.Name))
		}
		return expected, nil
	}
	return "", nil
}

// Record release in the same ref transaction that deletes the branch. A retry
// can then leave a newly-created ref alone even if it has exactly the old SHA.
func removeOwnedBranch(m *Manifest, r *RepoState) error {
	complete, err := branchReleaseComplete(m, r)
	if err != nil || complete {
		return err
	}
	if r.Intent != IntentRemove && r.Intent != IntentRelease {
		return failure("ownership", r.Repository.Name, fmt.Errorf("repository %s: branch release has no recorded intent", r.Repository.Name))
	}
	checkpoint, expected, err := branchReleaseRef(m, r)
	if err != nil {
		return err
	}
	revision, err := branchRemovalRevision(m, r)
	if err != nil {
		return err
	}
	// Use a single empty blob per repository so the marker never pins discarded commits.
	tombstone, err := git(r.Origin, "hash-object", "-w", "--no-filters", "--", os.DevNull)
	if err != nil {
		return err
	}
	ref := "refs/heads/" + workspaceName(m)
	var transaction strings.Builder
	fmt.Fprintf(&transaction, "start\noption no-deref\ncreate %s %s\noption no-deref\n", checkpoint, tombstone)
	if revision == "" {
		fmt.Fprintf(&transaction, "verify %s %s\n", ref, strings.Repeat("0", len(expected)))
	} else {
		fmt.Fprintf(&transaction, "delete %s %s\n", ref, revision)
	}
	transaction.WriteString("prepare\ncommit\n")
	cmd := exec.Command("git", "-C", r.Origin, "update-ref", "--stdin")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdin = strings.NewReader(transaction.String())
	if output, err := cmd.CombinedOutput(); err != nil {
		return failure("preflight", r.Repository.Name, fmt.Errorf("repository %s: atomic branch release failed: %s: %w", r.Repository.Name, redactURLCredentials(strings.TrimSpace(string(output))), err))
	}
	return nil
}
