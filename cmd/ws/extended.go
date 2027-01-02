package main

import (
	"encoding/json"
	"fmt"
	"github.com/d1ys3nk0/ws/internal/ws"
	"io"
	"os"
	"strings"
)

func runExtended(e *ws.Engine, command, arg, workspace, cwd string, o options, output func(any) error, setWorkspace func(string)) (bool, error) {
	switch command {
	case "add", "diff", "publish", "export", "restore", "cleanup":
	default:
		return false, nil
	}
	var m *ws.Manifest
	var snapshot ws.Snapshot
	var err error
	if command == "restore" {
		file, err := os.Open(arg)
		if err != nil {
			return true, err
		}
		defer file.Close()
		decoder := json.NewDecoder(file)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&snapshot); err != nil {
			return true, err
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return true, fmt.Errorf("snapshot must contain exactly one JSON object")
		}
	} else {
		m, err = e.Select(arg, workspace)
		if err != nil {
			return true, err
		}
		setWorkspace(m.Workspace)
	}
	if o.reviewStatus {
		return true, output(newReviewResult(e, m))
	}
	if command == "diff" {
		report, err := e.Diff(m, ws.DiffOptions{Only: o.only, Committed: o.committed, Patch: o.patch})
		if outErr := output(report); outErr != nil {
			return true, outErr
		}
		if err != nil {
			return true, incompleteResultError{command: command}
		}
		return true, nil
	}
	if command == "export" {
		snapshot, err := e.Export(m)
		if err != nil {
			return true, err
		}
		return true, renderJSON(os.Stdout, snapshot)
	}
	if o.dry {
		var plan ws.OperationPlan
		switch command {
		case "add":
			plan = e.AddPlan(m, o.only)
		case "publish":
			switch {
			case o.review:
				plan = e.PublishReviewPlan(m)
			case o.refreshReviews:
				plan = e.RefreshReviewsPlan(m)
			default:
				plan = e.PublishPlan(m)
			}
		case "restore":
			plan = e.RestorePlan(&snapshot, o.name, o.fetch)
		case "cleanup":
			plan = e.CleanupPlan(m)
		}
		if err := output(newDryRunResult(plan)); err != nil {
			return true, err
		}
		if len(plan.Blockers) > 0 {
			return true, incompleteResultError{command: command}
		}
		return true, nil
	}
	err = e.Mutate(func() error {
		if command != "restore" {
			m, err = e.Select(workspaceIdentity(m), workspace)
			if err != nil {
				return err
			}
		}
		switch command {
		case "add":
			return e.Add(m, o.only)
		case "publish":
			switch {
			case o.review:
				_, err = e.PublishReview(m, o.title, o.description)
			case o.refreshReviews:
				_, err = e.RefreshReviews(m)
			default:
				err = e.Publish(m)
			}
			return err
		case "restore":
			m, err = e.Restore(&snapshot, o.name, o.fetch)
			return err
		case "cleanup":
			return e.Cleanup(m)
		}
		return nil
	})
	if command == "cleanup" && !o.noCD && !o.json && m != nil && withinPath(cwd, m.Workspace) {
		if _, statErr := os.Stat(cwd); os.IsNotExist(statErr) {
			if navErr := navigate(e.Root); err == nil {
				err = navErr
			}
		}
	}
	if err != nil {
		failure := operationFailure(command, m, err).(*operationError)
		if (o.review || o.refreshReviews) && m != nil {
			checkpoint := newReviewResult(e, m)
			failure.Checkpoint = &checkpoint
			if o.review {
				failure.NextAction += " --review"
			} else {
				failure.NextAction += " --refresh-reviews"
			}
		}
		if command == "add" {
			only := o.only
			if m != nil && len(m.Expansion) > 0 {
				only = strings.Join(m.Expansion, ",")
			}
			failure.NextAction += " --only " + shellQuote(only)
		}
		if command == "restore" {
			failure.NextAction = "Inspect and repair the reported failure, then rerun: ws --workspace " + shellQuote(e.Root) + " restore " + shellQuote(arg) + " --name " + shellQuote(o.name)
			if o.fetch {
				failure.NextAction += " --fetch"
			}
		}
		return true, failure
	}
	if command == "add" || command == "restore" {
		return true, output(newCreateResult(m))
	}
	if command == "publish" {
		if o.review || o.refreshReviews {
			return true, output(newReviewResult(e, m))
		}
		return true, output(newPublicationResult(m))
	}
	return true, output(cleanupResult{commandResult: commandResult{Command: command, Complete: true, Workspace: e.Root}, WorkspaceID: m.WorkspaceID, State: m.State})
}

type cleanupResult struct {
	commandResult
	WorkspaceID string       `json:"workspace_id"`
	State       ws.Lifecycle `json:"state"`
}

type publicationRepositoryResult struct {
	Name string `json:"name"`
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
}
type publicationResult struct {
	WorkspaceID  string                        `json:"workspace_id"`
	Repositories []publicationRepositoryResult `json:"repositories"`
}

func newPublicationResult(m *ws.Manifest) publicationResult {
	result := publicationResult{WorkspaceID: workspaceIdentity(m), Repositories: []publicationRepositoryResult{}}
	for i := 1; i <= len(m.Repositories); i++ {
		r := m.Repositories[i%len(m.Repositories)]
		result.Repositories = append(result.Repositories, publicationRepositoryResult{Name: r.Repository.Name, Ref: "refs/heads/" + workspaceBranch(m), SHA: m.Published[r.Repository.Name]})
	}
	return result
}

type reviewResult struct {
	WorkspaceID string            `json:"workspace_id"`
	State       ws.Lifecycle      `json:"state"`
	Published   map[string]string `json:"published"`
	Reviews     []ws.Review       `json:"reviews"`
}

func newReviewResult(e *ws.Engine, m *ws.Manifest) reviewResult {
	published := m.Published
	if published == nil {
		published = map[string]string{}
	}
	return reviewResult{WorkspaceID: m.WorkspaceID, State: m.State, Published: published, Reviews: e.ReviewStatus(m)}
}
