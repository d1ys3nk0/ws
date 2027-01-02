package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/d1ys3nk0/ws/internal/ws"
)

type pushResult struct {
	repositories []ws.PushRepositoryResult
	complete     bool
}

func (p *terminalProgress) applyUpdate(row *repositoryRow, result any) {
	if p.dry {
		return
	}
	switch r := result.(type) {
	case ws.TreeRepository:
		p.setTreeRow(row, newTreeRepositoryResult(r))
	case ws.PushRepositoryResult:
		row.values = []string{r.Trunk, r.Revision}
	case ws.PullRepositoryResult:
		revision := abbreviated(r.After)
		if r.Outcome == ws.PullUpdated {
			revision = abbreviated(r.Before) + " → " + revision
		}
		row.values = []string{r.Trunk, revision}
	case ws.ProgressRevision:
		row.values = []string{r.Ref, r.Revision}
	case ws.CloneRepository:
		row.values = []string{r.Trunk, r.Path}
	case ws.DiffRepository:
		p.setDiffRow(row, r)
	case ws.AuditRepository:
		if p.command == "check" {
			row.values = []string{r.Origin}
		}
	case ws.ProgressWorktree:
		switch p.command {
		case "create", "add", "restore":
			row.values = []string{abbreviated(r.Baseline), r.Path}
		case "refresh":
			row.values = []string{abbreviated(r.Baseline), abbreviated(r.Source)}
		case "merge":
			row.values = []string{abbreviated(r.Source), abbreviated(r.Target)}
		}
	}
}

func (p *terminalProgress) setTreeRow(row *repositoryRow, r treeRepositoryResult) {
	state := workingTreeState(r)
	if r.SyncState != nil && *r.SyncState == "error" {
		state = "error"
	}
	row.state, row.resultState = state, state
	cells := inspectionCells(r)
	if p.command == "list" {
		row.values = []string{filepath.Base(row.key.workspace), cells[0]}
	} else {
		row.values = cells
	}
}

func (p *terminalProgress) setDiffRow(row *repositoryRow, r ws.DiffRepository) {
	row.state = "unchanged"
	if len(r.Files) > 0 || len(r.Untracked) > 0 {
		row.state = "changed"
	}
	if r.Error != "" {
		row.state = "failed"
	}
	row.values = []string{abbreviated(r.Base), abbreviated(r.Source), fmt.Sprint(len(r.Files)), fmt.Sprint(len(r.Untracked))}
}

// accept reconciles the already visible rows with the authoritative result.
// Command-specific detail stays in the footer and is emitted once.
func (p *terminalProgress) accept(result any) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.shown {
		return false
	}
	out := &p.details
	row := func(name string) *repositoryRow { return p.row(repositoryKey{name: name}) }
	switch v := result.(type) {
	case inspectionResult:
		for _, change := range v.ConfigurationDrift {
			fmt.Fprintln(out, "Configuration: "+change)
		}
		if v.Lifecycle != nil {
			fmt.Fprintf(out, "Workspace: %s (%s)\n", v.Lifecycle.WorkspaceID, humanLifecycle(v.Lifecycle.State))
		} else {
			fmt.Fprintln(out, "Base workspace (remote comparisons use cached refs)")
		}
		unselected := 0
		for _, r := range v.Repositories {
			if r.TreeState == "not selected" && !v.verbose {
				unselected++
				continue
			}
			p.setTreeRow(row(r.Name), r)
		}
		_ = renderInspectionDetails(out, v, p.style, unselected)
	case overviewResult:
		p.acceptOverview(v)
	case pushResult:
		count := map[ws.PushOutcome]int{}
		for _, r := range v.repositories {
			item := row(r.Name)
			item.state = string(r.Outcome)
			p.applyUpdate(item, r)
			count[r.Outcome]++
			if r.Outcome == ws.PushSkipped {
				fmt.Fprintln(out, r.Name+": no origin remote")
			}
		}
		label := "Push complete"
		if !v.complete {
			label = "Push incomplete"
		}
		p.summary = fmt.Sprintf("%s · %d pushed · %d unchanged", label, count[ws.PushPushed], count[ws.PushUnchanged])
		if count[ws.PushSkipped] > 0 {
			p.summary += fmt.Sprintf(" · %d skipped", count[ws.PushSkipped])
		}
	case pullResult:
		count := map[ws.PullOutcome]int{}
		for _, r := range v.Repositories {
			item := row(r.Name)
			item.state = string(r.Outcome)
			p.applyUpdate(item, r)
			count[r.Outcome]++
			if r.Error != "" {
				fmt.Fprintf(out, "%s: %s\n", r.Name, r.Error)
			}
		}
		label := "Pull complete"
		if !v.Complete {
			label = "Pull incomplete"
		}
		p.summary = fmt.Sprintf("%s · %d cloned · %d updated · %d unchanged", label, count[ws.PullCloned], count[ws.PullUpdated], count[ws.PullUnchanged])
		if count[ws.PullFailed] > 0 {
			p.summary += fmt.Sprintf(" · %d failed", count[ws.PullFailed])
		}
	case ws.CloneResult:
		if v.Root != "" {
			fmt.Fprintln(out, "Cloned root: "+v.Root)
		}
		if v.Warning != "" {
			fmt.Fprintln(out, p.style.paint(semanticYellow, "Warning:")+" "+v.Warning)
		}
	case ws.DiffReport:
		for _, r := range v.Repositories {
			p.setDiffRow(row(r.Name), r)
			if r.Error != "" || len(r.Files) > 0 || len(r.Untracked) > 0 || r.Patch != "" {
				fmt.Fprintf(out, "%s (%s..%s)\n", r.Name, r.Base, r.Source)
				renderDiffDetails(out, r)
			}
		}
	case ws.AuditReport:
		for _, r := range v.Repositories {
			item := row(r.Name)
			item.state = "issues"
			if r.Clean {
				item.state = "clean"
			}
			p.applyUpdate(item, r)
		}
		p.findings("Findings", v.Issues)
	case ws.PruneReport:
		if len(v.Actions) > 0 {
			fmt.Fprintln(out, p.style.paint(semanticCyanBold, "Actions"))
		}
		for _, action := range v.Actions {
			fmt.Fprintf(out, "  %s · %s · %s · %s", action.Repository, action.Action, action.Target, tableStatus(p.style, action.Status))
			if action.Detail != "" {
				fmt.Fprintf(out, " · %s", action.Detail)
			}
			fmt.Fprintln(out)
		}
		p.findings("Remaining findings", v.RemainingIssues)
	case createResult:
		for _, r := range v.Repositories {
			item := row(r.Name)
			item.state = "ready"
			p.applyUpdate(item, ws.ProgressWorktree{Baseline: r.Base, Path: r.Path})
		}
		fmt.Fprintf(out, "Workspace %s · %s\n", v.WorkspaceID, v.Workspace)
	case publicationResult:
		for _, r := range v.Repositories {
			item := row(r.Name)
			item.state = "published"
			p.applyUpdate(item, ws.ProgressRevision{Ref: r.Ref, Revision: r.SHA})
		}
		fmt.Fprintln(out, "Workspace "+v.WorkspaceID)
	case mergeResult:
		for _, r := range v.Repositories {
			item := row(r.Name)
			if r.Merged {
				item.state = "merged"
			}
			p.applyUpdate(item, ws.ProgressWorktree{Source: r.Source, Target: r.Target})
		}
		fmt.Fprintf(out, "Workspace %s · %s\n", v.WorkspaceID, humanLifecycle(v.State))
	case refreshResult:
		for _, r := range v.Repositories {
			p.applyUpdate(row(r.Name), ws.ProgressWorktree{Baseline: r.Base, Source: r.Source})
		}
		fmt.Fprintln(out, "Workspace "+v.WorkspaceID)
	case dropResult:
		if v.State == ws.StateDiscarded {
			fmt.Fprintf(out, "Workspace %s · discard recorded, worktrees retained\n", v.WorkspaceID)
			return true
		}
		for _, r := range v.Repositories {
			if r.Removed {
				row(r.Name).state = "removed"
			}
		}
		fmt.Fprintf(out, "Workspace %s · %d recovery backups\n", v.WorkspaceID, len(v.Backups))
	case commandResult:
		fmt.Fprintln(out, "Workspace "+v.Workspace)
	case dryRunResult, ws.ConfigurationAdoption, ws.RecoveryResult:
		_ = renderHumanStyled(out, v, p.style)
	default:
		return false
	}
	return true
}

func (p *terminalProgress) findings(label string, issues []ws.AuditIssue) {
	if len(issues) == 0 {
		return
	}
	fmt.Fprintln(&p.details, p.style.paint(semanticRed, label))
	for _, issue := range issues {
		parts := []string{issue.Repository, issue.Kind}
		if target := auditIssueTarget(issue); target != "" {
			parts = append(parts, target)
		}
		fmt.Fprintln(&p.details, "  "+strings.Join(append(parts, issue.Detail), " · "))
	}
}

func (p *terminalProgress) acceptOverview(v overviewResult) {
	for _, w := range v.Workspaces {
		for _, r := range w.Inspection {
			p.setTreeRow(p.row(repositoryKey{workspace: w.Workspace, name: r.Name}), r)
		}
		dirty := "unknown"
		if w.Dirty != nil {
			dirty = fmt.Sprint(*w.Dirty)
		}
		marker := ""
		if w.current {
			marker = "@ "
		}
		fmt.Fprintf(&p.details, "%s%s (%s) · %d repositories · dirty %s · base %s · %s · %s\n",
			marker, w.Name, w.WorkspaceID, w.RepositoryCount, dirty, w.BaseUpdate, w.Operation, age(time.Now(), w.CreatedAt))
		for _, change := range w.ConfigurationDrift {
			fmt.Fprintln(&p.details, "  Configuration: "+change)
		}
	}
}
