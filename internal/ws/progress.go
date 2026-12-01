package ws

// ProgressUpdate starts a phase with its repository list or updates one row.
// Workspace and Unselected describe the phase when known. Result carries an
// optional repository result from the operation. The engine does not depend on
// a reporter.
type ProgressUpdate struct {
	Phase        string
	Repositories []string
	Repository   string
	State        string
	Workspace    string
	Unselected   []string
	Result       any
}

type ProgressFunc func(ProgressUpdate)

type repositoryProgress struct {
	report ProgressFunc
	active string
}

func beginProgress(report ProgressFunc, phase string, names []string) repositoryProgress {
	if report != nil {
		report(ProgressUpdate{Phase: phase, Repositories: names})
	}
	return repositoryProgress{report: report}
}

func progressFor[T any](report ProgressFunc, phase string, repositories []T, name func(T) string) repositoryProgress {
	var names []string
	if report != nil {
		names = make([]string, len(repositories))
		for i, repository := range repositories {
			names[i] = name(repository)
		}
	}
	return beginProgress(report, phase, names)
}

func configuredName(r Repository) string         { return r.Name }
func canonicalName(r canonicalRepository) string { return r.repository.Name }
func stateName(r RepoState) string               { return r.Repository.Name }

func (p *repositoryProgress) start(name string) {
	if p.report != nil && p.active != name {
		p.active = name
		p.report(ProgressUpdate{Repository: name, State: "running"})
	}
}

func (p *repositoryProgress) done(state string) { p.result(state, nil) }

func (p *repositoryProgress) result(state string, result any) {
	if p.active != "" {
		p.report(ProgressUpdate{Repository: p.active, State: state, Result: result})
		p.active = ""
	}
}

// failActive runs on exit from a phase that may return early. A completed
// repository always clears the active row before the next repository starts.
func (p *repositoryProgress) failActive() { p.done("failed") }

func (p *repositoryProgress) finish(err error, state string) {
	p.finishResult(err, state, nil)
}

func (p *repositoryProgress) finishResult(err error, state string, result any) {
	if err != nil {
		state = "failed"
	}
	p.result(state, result)
}

func childFirstProgress(report ProgressFunc, phase string, states []RepoState) repositoryProgress {
	var names []string
	if report != nil && len(states) != 0 {
		names = make([]string, len(states))
		for i := range states {
			names[i] = stateName(states[(i+1)%len(states)])
		}
	}
	return beginProgress(report, phase, names)
}

func reverseProgress(report ProgressFunc, phase string, states []RepoState) repositoryProgress {
	var names []string
	if report != nil {
		names = make([]string, len(states))
		for i := range states {
			names[i] = stateName(states[len(states)-1-i])
		}
	}
	return beginProgress(report, phase, names)
}

func (p *repositoryProgress) preview(before int, blockers []string) {
	if len(blockers) > before {
		p.done("blocked")
	} else {
		p.done("validated")
	}
}

func (p *repositoryProgress) worktree(state string, r *RepoState) {
	p.result(state, ProgressWorktree{Path: r.Path, Baseline: r.Base, Source: r.Source, Target: r.Target})
}

// ProgressWorktree carries repository data from a managed-worktree checkpoint.
type ProgressWorktree struct {
	Path, Baseline, Source, Target string
}

// ProgressRevision carries a ref and its observed revision for synchronization.
type ProgressRevision struct {
	Ref      string
	Revision string
}
