package ws

import (
	"fmt"
	"os"
)

func retainedLifecycle(state Lifecycle) bool {
	switch state {
	case StateIntegrated, StateFinalizing, StateDiscarded, StateDiscardFinalizing, StateRemoteIntegrated, StateRemoteFinalizing:
		return true
	default:
		return false
	}
}

func retainedDrop(m *Manifest) bool {
	return m.State == StateDiscarded || m.State == StateDiscardFinalizing
}

func (e *Engine) inspectDiscard(m *Manifest) ([]string, []error) {
	if e.Force {
		return nil, []error{failure("usage", "", fmt.Errorf("--keep and --force cannot be combined for discard"))}
	}
	if m.State == StateDropped && m.Keep {
		return nil, nil
	}
	if m.State != StateReady && m.State != StateDiscarded {
		return nil, []error{failure("lifecycle", "", fmt.Errorf("workspace cannot record discard in state %s; complete the current operation", m.State))}
	}
	if err := e.ensureCurrentSelection(m); err != nil {
		return nil, []error{err}
	}
	sources := make([]string, len(m.Repositories))
	var blockers []error
	for i := range m.Repositories {
		r := &m.Repositories[i]
		source, err := e.inspectRetainedCheckout(m, r, false)
		if err != nil {
			blockers = append(blockers, err)
			continue
		}
		sources[i] = source
	}
	return sources, blockers
}

func (e *Engine) retainDiscard(m *Manifest) error {
	sources, blockers := e.inspectDiscard(m)
	if len(blockers) != 0 {
		return blockers[0]
	}
	if m.State != StateReady {
		return nil
	}
	for i, source := range sources {
		m.Repositories[i].Source = source
	}
	m.State, m.Keep = StateDiscarded, true
	return e.store.save(m)
}

func (e *Engine) retainDiscardPlan(plan OperationPlan, m *Manifest) OperationPlan {
	if err := e.legacyMutationGuard(); err != nil {
		plan.Blockers = []string{err.Error()}
		plan.BlockerCode = cleanupBlockerCode(err)
		return plan
	}
	_, blockers := e.inspectDiscard(m)
	for _, err := range blockers {
		plan.Blockers = append(plan.Blockers, err.Error())
	}
	checkpoint := "pending"
	if len(blockers) != 0 {
		checkpoint = "blocked"
		plan.BlockerCode = cleanupBlockerCode(blockers[0])
	} else if m.State != StateReady {
		checkpoint = "complete"
	}
	plan.Steps = append(plan.Steps, PlanStep{Phase: "authorize-discard", Target: m.Workspace, Effect: "record discard revisions and retain worktrees", Checkpoint: checkpoint})
	return plan
}

func (e *Engine) inspectRetainedCheckout(m *Manifest, r *RepoState, removing bool) (_ string, errOut error) {
	defer classify(&errOut, "preflight", r.Repository.Name)
	if !r.Owned || r.Removed {
		return "", failure("ownership", r.Repository.Name, fmt.Errorf("repository %s: no active owned checkout", r.Repository.Name))
	}
	if err := e.owned(m, r); err != nil {
		return "", err
	}
	if removing {
		if err := clean(r.Path); err != nil {
			return "", err
		}
	}
	source, err := head(r.Path)
	if err != nil {
		return "", err
	}
	trees, err := inventoryWorktrees(r.Origin)
	if err != nil {
		return "", err
	}
	for _, tree := range trees {
		if tree.Path == r.Path && tree.Head == source && tree.Branch == workspaceName(m) && !tree.Prunable {
			if removing && tree.Locked && r.CheckoutCustody != "external" {
				return "", fmt.Errorf("repository %s: worktree is locked; inspect the lock before cleanup", r.Repository.Name)
			}
			if m.State != StateReady && source != r.Source {
				return "", failure("revision-changed", r.Repository.Name, fmt.Errorf("repository %s: source changed after authorization; preserve new work before restoring recorded revision %s", r.Repository.Name, r.Source))
			}
			return source, nil
		}
	}
	return "", failure("ownership", r.Repository.Name, fmt.Errorf("repository %s: worktree registration changed", r.Repository.Name))
}

func (e *Engine) checkRetainedRemoval(m *Manifest, r *RepoState) (errOut error) {
	defer classify(&errOut, "preflight", r.Repository.Name)
	if err := validateOrigin(r.Origin, r.Repository); err != nil {
		return err
	}
	if r.Removed {
		return nil
	}
	switch m.State {
	case StateRemoteIntegrated, StateRemoteFinalizing:
		if review, ok := m.Reviews[r.Repository.Name]; ok && review.Verification != "verified" {
			return failure("integration-unverified", r.Repository.Name, fmt.Errorf("repository %s: latest review status did not verify integration; run ws publish --refresh-reviews before cleanup", r.Repository.Name))
		}
		root := m.Repositories[0]
		proofs := []struct{ path, ref, expected string }{
			{root.Origin, remoteVerificationRef(m), root.Target},
			{r.Origin, remoteProofRef(m, r), r.Target},
			{r.Origin, remoteSourceProofRef(m, r), r.Source},
		}
		for _, proof := range proofs {
			if matchesRemoteProof(proof.path, proof.ref, proof.expected) {
				continue
			}
			recovery := "run ws publish --refresh-reviews before cleanup"
			if m.State == StateRemoteFinalizing {
				recovery = fmt.Sprintf("restore recorded ref %s to %s in %s before retrying cleanup", proof.ref, proof.expected, proof.path)
			}
			return failure("integration-unverified", r.Repository.Name, fmt.Errorf("repository %s: remote integration or source proof is missing or changed; %s", r.Repository.Name, recovery))
		}
	case StateIntegrated, StateFinalizing:
		if err := e.checkDropTarget(r); err != nil {
			return err
		}
	}
	if r.Intent == IntentRelease {
		detached, err := inspectExternalRelease(m, r)
		if err != nil || detached {
			return err
		}
	}
	if r.Intent == IntentRemove {
		if _, err := os.Lstat(r.Path); os.IsNotExist(err) {
			_, err := branchRemovalRevision(m, r)
			return err
		}
	}
	if _, err := e.inspectRetainedCheckout(m, r, true); err != nil {
		return err
	}
	if r.CheckoutCustody == "external" {
		return nil
	}
	return e.cleanupSafety("cleanup", m, r)
}

func remoteProofRef(m *Manifest, r *RepoState) string {
	return "refs/ws/reviews/" + m.WorkspaceID + "/" + r.Repository.Name
}

func remoteSourceProofRef(m *Manifest, r *RepoState) string {
	return "refs/ws/review-sources/" + m.WorkspaceID + "/" + r.Repository.Name
}

func remoteVerificationRef(m *Manifest) string {
	return "refs/ws/review-verifications/" + m.WorkspaceID
}

func matchesRemoteProof(path, ref, expected string) bool {
	const format = "%(objectname)%09%(objecttype)%09%(symref)%09%(refname)"
	row, err := git(path, "--no-replace-objects", "for-each-ref", "--format="+format, ref)
	return err == nil && row == expected+"\tcommit\t\t"+ref
}

// Reject refs used by another checkout before removing the branch. Git permits
// update-ref to delete a checked-out branch, so compare-and-swap alone is insufficient.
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
	branches, err := inventoryBranches(r.Origin)
	if err != nil {
		return "", err
	}
	expected := r.Source
	if expected == "" {
		expected = r.Base
	}
	actual := branches[workspaceName(m)]
	if actual != "" && actual != expected {
		return "", failure("revision-changed", r.Repository.Name, fmt.Errorf("repository %s: branch changed before cleanup; preserve it before retry", r.Repository.Name))
	}
	return actual, nil
}

func removeOwnedBranch(m *Manifest, r *RepoState) error {
	revision, err := branchRemovalRevision(m, r)
	if err != nil || revision == "" {
		return err
	}
	ref := "refs/heads/" + workspaceName(m)
	_, err = git(r.Origin, "update-ref", "-d", ref, revision)
	return err
}

// An external checkout may be detached if the branch release was interrupted.
// The recorded path still has to be the registered linked checkout at the
// authorized revision, and the checkout itself is never removed.
func inspectExternalRelease(m *Manifest, r *RepoState) (bool, error) {
	if r.CheckoutCustody != "external" || r.BranchCustody != "ws" || r.Repository.Name != "root" {
		return false, fmt.Errorf("repository %s: invalid external branch release", r.Repository.Name)
	}
	actual, err := os.Lstat(r.Path)
	if err != nil || !actual.IsDir() || canonicalPath(r.Path) != r.Path {
		return false, fmt.Errorf("external root worktree is unavailable; restore its registered checkout before cleanup")
	}
	if err := validateCheckoutRoot(r.Path, r.Repository.Name); err != nil {
		return false, err
	}
	common, err := commonDir(r.Path)
	if err != nil {
		return false, err
	}
	originCommon, err := commonDir(r.Origin)
	if err != nil {
		return false, err
	}
	if common != originCommon {
		return false, failure("ownership", r.Repository.Name, fmt.Errorf("external root repository changed during branch release"))
	}
	trees, err := inventoryWorktrees(r.Origin)
	if err != nil {
		return false, err
	}
	expected := r.Source
	if expected == "" {
		expected = r.Base
	}
	for _, tree := range trees {
		if tree.Path != r.Path || tree.Prunable {
			continue
		}
		switch tree.Branch {
		case workspaceName(m):
			return false, nil
		case "":
			revision, err := head(r.Path)
			if err != nil {
				return false, err
			}
			if tree.Head == expected && revision == expected {
				if err := clean(r.Path); err != nil {
					return false, err
				}
				_, err := branchRemovalRevision(m, r)
				return true, err
			}
		}
	}
	return false, failure("ownership", r.Repository.Name, fmt.Errorf("external root changed during branch release; inspect checkout and preserve its changes before retry"))
}
