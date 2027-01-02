package ws

import (
	"errors"
	"fmt"
	"os"
)

func cleanupBlockerCode(err error) string {
	var operation *Error
	if errors.As(err, &operation) {
		return operation.Code
	}
	return "preflight"
}

func (e *Engine) CleanupPlan(m *Manifest) OperationPlan {
	plan, _ := e.cleanupPlan(m)
	return plan
}

func (e *Engine) cleanupPlan(m *Manifest) (OperationPlan, error) {
	plan := OperationPlan{Command: "cleanup", DryRun: true, WorkspaceID: workspaceSelector(m), Workspace: m.Workspace, Steps: []PlanStep{}, Blockers: []string{}, Unverified: []string{}}
	var firstBlocker error
	block := func(err error) {
		if firstBlocker == nil {
			firstBlocker = err
			plan.BlockerCode = cleanupBlockerCode(err)
		}
		plan.Blockers = append(plan.Blockers, err.Error())
	}
	if !m.Keep || (!retainedLifecycle(m.State) && m.State != StateDropped) {
		block(failure("lifecycle", "", fmt.Errorf("managed workspace has no retained integration or discard awaiting cleanup")))
		return plan, firstBlocker
	}
	if m.State == StateDropped {
		plan.Steps = append(plan.Steps, PlanStep{Phase: "complete", Target: m.Workspace, Effect: "cleanup already complete", Checkpoint: "complete"})
		return plan, nil
	}
	if err := e.legacyMutationGuard(); err != nil {
		block(err)
		return plan, firstBlocker
	}
	if err := e.ensureCurrentSelection(m); err != nil {
		block(err)
		return plan, firstBlocker
	}

	// Force is scoped to the operation that received it.
	validation := *e
	validation.Force = false
	checkpoints := make(map[string]string, len(m.Repositories))
	recordRelease := make(map[string]bool)
	progress := progressFor(e.Progress, "preflight", m.Repositories, stateName)
	for i := range m.Repositories {
		r := &m.Repositories[i]
		name := r.Repository.Name
		progress.start(name)
		before := len(plan.Blockers)
		checkpoints[name] = "pending"
		if err := validation.checkRetainedRemoval(m, r); err != nil {
			checkpoints[name] = "blocked"
			block(err)
		} else if r.Removed {
			checkpoints[name] = "complete"
		} else if released, err := branchReleaseComplete(m, r); err != nil {
			checkpoints[name] = "blocked"
			block(err)
		} else if released {
			recordRelease[name] = true
		}
		progress.preview(before, plan.Blockers)
	}
	hooks := func(r RepoState, phase, path string) {
		for _, h := range r.Repository.Hooks[phase] {
			key := r.Repository.Name + "/" + phase + "/" + h.ID
			state := m.Hooks[key].Status
			if state == "" {
				state = "pending"
			}
			if state == "running" {
				block(failure("interruption", r.Repository.Name, fmt.Errorf("hook %s interrupted; acknowledge effects with ws recover before retry", key)))
			}
			plan.Steps = append(plan.Steps, PlanStep{Phase: phase, Repository: r.Repository.Name, Target: path, Effect: "run " + h.ID, Checkpoint: state})
			if state != "complete" {
				plan.Unverified = append(plan.Unverified, "hook "+key+" effects and result")
			}
		}
	}
	canRunDropBefore := func(r RepoState) bool {
		if r.Removed || recordRelease[r.Repository.Name] || r.Intent == IntentRelease {
			return false
		}
		if r.Intent == IntentRemove {
			_, err := os.Lstat(r.Path)
			return !os.IsNotExist(err)
		}
		return true
	}
	discard := retainedDrop(m)
	if root := m.Repositories[0]; discard && canRunDropBefore(root) {
		hooks(root, HookDropBefore, root.Path)
	}
	for i := len(m.Repositories) - 1; i >= 0; i-- {
		r := m.Repositories[i]
		if discard && i != 0 && canRunDropBefore(r) {
			hooks(r, HookDropBefore, r.Path)
		}
		phase, effect := "cleanup", "remove owned worktree and branch"
		if recordRelease[r.Repository.Name] {
			phase, effect = "record-release", "record completed worktree release"
		} else if r.CheckoutCustody == "external" {
			effect = "release workspace ownership of external checkout"
		}
		plan.Steps = append(plan.Steps, PlanStep{Phase: phase, Repository: r.Repository.Name, Target: r.Path, Effect: effect, Checkpoint: checkpoints[r.Repository.Name]})
		if discard {
			hooks(r, HookDropAfter, r.Origin)
		}
	}
	if m.State == StateIntegrated || m.State == StateFinalizing {
		for i := 1; i <= len(m.Repositories); i++ {
			r := m.Repositories[i%len(m.Repositories)]
			hooks(r, HookMergeAfter, r.Origin)
		}
	}
	return plan, firstBlocker
}

func (e *Engine) Cleanup(m *Manifest) error {
	if _, err := e.cleanupPlan(m); err != nil {
		return err
	}
	if m.State == StateDropped {
		return nil
	}
	switch m.State {
	case StateDiscarded:
		m.State = StateDiscardFinalizing
	case StateIntegrated:
		m.State = StateFinalizing
	case StateRemoteIntegrated:
		m.State = StateRemoteFinalizing
	}
	if err := e.store.save(m); err != nil {
		return err
	}
	finalization := *e
	finalization.Force = false
	if m.State == StateDiscardFinalizing {
		return finalization.finalizeDrop("cleanup", m)
	}
	return finalization.finalizeMerge(m)
}
