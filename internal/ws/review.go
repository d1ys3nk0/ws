package ws

import (
	"errors"
	"fmt"
	"strings"

	"github.com/d1ys3nk0/ws/internal/forge"
)

// Review records a remote request and the workspace revision published for it.
type Review struct {
	Repository         string `json:"repository"`
	Provider           string `json:"provider"`
	Scheme             string `json:"scheme"`
	Host               string `json:"host"`
	Project            string `json:"project"`
	ID                 int    `json:"id"`
	URL                string `json:"url"`
	TargetBranch       string `json:"target_branch"`
	SourceRevision     string `json:"source_revision"`
	State              string `json:"state"`
	Verification       string `json:"verification"`
	IntegratedRevision string `json:"integrated_revision,omitempty"`
}

func validateReviews(p *persistedManifest) error {
	retained := p.State == StateRemoteIntegrated || p.State == StateRemoteFinalizing
	if retained && (p.Version != 5 || len(p.Reviews) == 0) {
		return errors.New("retained remote integration requires a verified review checkpoint")
	}
	for name, review := range p.Reviews {
		repo, selected := p.Repositories[name]
		client, err := forge.Open(review.Scheme + "://" + review.Host + "/" + review.Project + ".git")
		if !selected || review.Repository != name || err != nil || client != review.client() ||
			review.ID < 1 || client.URL(review.ID) != review.URL ||
			!validBranch(review.TargetBranch) || !objectPattern.MatchString(review.SourceRevision) {
			return fmt.Errorf("invalid review checkpoint for %s", name)
		}
		switch review.State {
		case "open", "closed", "locked", "merged", "unverified":
		default:
			return fmt.Errorf("invalid review state for %s", name)
		}
		switch review.Verification {
		case "pending", "closed", "locked", "publication-changed", "local-source-changed", "provider-source-changed",
			"provider-unverified", "review-target-changed", "target-unverified", "local-unverified", "verified":
		default:
			return fmt.Errorf("invalid review verification for %s", name)
		}
		if review.Verification == "verified" && review.IntegratedRevision == "" {
			return fmt.Errorf("missing verified integration revision for %s", name)
		}
		if review.IntegratedRevision != "" && (!objectPattern.MatchString(review.IntegratedRevision) ||
			review.State != "merged" || review.Verification != "verified") {
			return fmt.Errorf("invalid review integration proof for %s", name)
		}
		if retained && (review.SourceRevision != repo.Source || review.SourceRevision != p.Published[name]) {
			return fmt.Errorf("retained integration disagrees with the verified review for %s", name)
		}
		if p.State == StateRemoteFinalizing && review.IntegratedRevision == "" {
			return fmt.Errorf("retained cleanup is missing a verified review for %s", name)
		}
	}
	return nil
}

func (r Review) client() forge.Client {
	return forge.Client{Provider: r.Provider, Scheme: r.Scheme, Host: r.Host, Project: r.Project}
}

func (e *Engine) ReviewStatus(m *Manifest) []Review {
	reviews := []Review{}
	for i := 1; i <= len(m.Repositories); i++ {
		name := m.Repositories[i%len(m.Repositories)].Repository.Name
		if review, ok := m.Reviews[name]; ok {
			if review.SourceRevision != m.Published[name] && m.State == StateReady {
				review.Verification = "publication-changed"
				review.IntegratedRevision = ""
			}
			reviews = append(reviews, review)
		}
	}
	return reviews
}

func reviewForge(p changePublication) (forge.Client, error) {
	// The configured URL identifies the forge even when Git rewrites its transport.
	raw, err := git(p.state.Path, "config", "--get-all", "remote.origin.pushurl")
	if err != nil {
		raw, err = git(p.state.Path, "config", "--get-all", "remote.origin.url")
	}
	if err != nil || strings.Contains(raw, "\n") {
		return forge.Client{}, errors.New("review requires a single configured publication destination")
	}
	return forge.Open(raw)
}

func reviewRemoteHead(p changePublication, ref string) (string, error) {
	raw, err := git(p.state.Path, "ls-remote", "--refs", "--", p.destination, ref)
	if err != nil {
		return "", fmt.Errorf("cannot read remote %s; verify Git credentials and connectivity", ref)
	}
	if raw == "" {
		return "", nil
	}
	sha, gotRef, ok := strings.Cut(raw, "\t")
	if !ok || gotRef != ref || !objectPattern.MatchString(sha) {
		return "", fmt.Errorf("remote returned an unexpected revision for %s", ref)
	}
	return sha, nil
}

func fetchReviewRevision(p changePublication, sha string) error {
	if reviewCommit(p.state.Path, sha) {
		return nil
	}
	if _, err := git(p.state.Path, "fetch", "--no-tags", "--no-write-fetch-head", "--", p.destination, sha); err != nil {
		return errors.New("cannot fetch advertised review revision; verify Git access and retry")
	}
	if !reviewCommit(p.state.Path, sha) {
		return errors.New("advertised review revision is not a commit")
	}
	return nil
}

func reviewCommit(path, sha string) bool {
	if !objectPattern.MatchString(sha) {
		return false
	}
	kind, err := git(path, "--no-replace-objects", "cat-file", "-t", sha)
	return err == nil && kind == "commit"
}

func reviewAncestor(path, source, target string) bool {
	_, err := git(path, "--no-replace-objects", "merge-base", "--is-ancestor", source, target)
	return err == nil
}

func reviewTarget(p changePublication) (string, error) {
	ref := "refs/heads/" + p.state.Repository.Trunk
	sha, err := reviewRemoteHead(p, ref)
	if err != nil {
		return "", err
	}
	if sha == "" {
		return "", fmt.Errorf("remote target %s is missing", ref)
	}
	if err := fetchReviewRevision(p, sha); err != nil {
		return "", err
	}
	return sha, nil
}

type reviewPublication struct {
	client     forge.Client
	existing   forge.Request
	target     string
	remoteHead string
}

func existingReview(requests []forge.Request, revision string) (forge.Request, error) {
	var open, exact forge.Request
	for _, request := range requests {
		if request.State == "open" || request.State == "locked" {
			if open.ID != 0 && open.ID != request.ID {
				return forge.Request{}, errors.New("multiple active reviews match the source and target branches")
			}
			open = request
		}
		if request.SourceRevision == revision && (exact.ID == 0 || request.State == "merged" && exact.State != "merged") {
			exact = request
		}
	}
	if open.ID != 0 {
		return open, nil
	}
	return exact, nil
}

func (e *Engine) preflightReview(m *Manifest, p changePublication) (reviewPublication, error) {
	target, err := reviewTarget(p)
	if err != nil {
		return reviewPublication{}, err
	}
	if reviewAncestor(p.state.Path, p.sha, target) {
		return reviewPublication{}, nil
	}
	diff, err := git(p.state.Path, "--no-replace-objects", "diff", "--raw", "--no-ext-diff", target+"..."+p.sha, "--")
	if err != nil || diff == "" {
		return reviewPublication{}, err
	}
	client, err := reviewForge(p)
	if err != nil {
		return reviewPublication{}, err
	}
	// Authenticate and look for the exact branch pair before publishing any repository.
	source, base := workspaceName(m), p.state.Repository.Trunk
	requests, err := client.List(source, base)
	if err != nil {
		return reviewPublication{}, err
	}
	existing, err := existingReview(requests, p.sha)
	if err != nil {
		return reviewPublication{}, err
	}
	recorded := m.Reviews[p.state.Repository.Name]
	if existing.ID == 0 && recorded.ID != 0 && recorded.client() == client && recorded.SourceRevision == p.sha {
		existing, err = client.Get(recorded.ID, source, base)
		if err != nil {
			return reviewPublication{}, err
		}
	}

	remote, err := reviewRemoteHead(p, "refs/heads/"+source)
	if err != nil {
		return reviewPublication{}, err
	}
	if remote != "" {
		if err := fetchReviewRevision(p, remote); err != nil {
			return reviewPublication{}, err
		}
		if !reviewAncestor(p.state.Path, remote, p.sha) {
			return reviewPublication{}, errors.New("remote workspace branch is not an ancestor of requested publication")
		}
	}
	return reviewPublication{client: client, existing: existing, target: target, remoteHead: remote}, nil
}

func (e *Engine) publishReview(m *Manifest, p *changePublication, review reviewPublication, title, description string) error {
	if err := e.publicationLocal(m, p); err != nil {
		return err
	}
	client, err := reviewForge(*p)
	if err != nil || client != review.client {
		return errors.New("forge project changed after review preflight")
	}
	source, base := workspaceName(m), p.state.Repository.Trunk
	target, err := reviewRemoteHead(*p, "refs/heads/"+base)
	if err != nil {
		return err
	}
	if target != review.target {
		return errors.New("remote target changed after review preflight; retry publication")
	}
	name, ref := p.state.Repository.Name, "refs/heads/"+source
	request := review.existing
	terminal := (request.State == "closed" || request.State == "merged") && request.SourceRevision == p.sha
	if !terminal {
		remote, err := reviewRemoteHead(*p, ref)
		if err != nil {
			return err
		}
		if remote != review.remoteHead && remote != p.sha {
			return errors.New("remote workspace branch changed after review preflight; retry publication")
		}
		if remote != p.sha {
			if _, err := git(p.state.Path, "push", "--", p.destination, p.sha+":"+ref); err != nil {
				return errors.New("branch publication failed; verify Git access and remote branch state")
			}
		}
		remote, err = reviewRemoteHead(*p, ref)
		if err != nil {
			return err
		}
		if remote != p.sha {
			return errors.New("remote workspace branch does not match the published revision; retry publication")
		}
	}
	if m.Published == nil {
		m.Published = map[string]string{}
	}
	m.Published[name] = p.sha
	if err := e.store.save(m); err != nil {
		return err
	}
	if request.ID == 0 {
		request, err = client.Create(source, base, title, description)
	} else {
		request, err = client.Get(request.ID, source, base)
	}
	if err != nil {
		return err
	}
	checkpoint := Review{
		Repository: name, Provider: client.Provider, Scheme: client.Scheme, Host: client.Host, Project: client.Project,
		ID: request.ID, URL: request.URL, TargetBranch: base, SourceRevision: p.sha,
		State: request.State, Verification: "pending",
	}
	if request.SourceRevision != p.sha {
		checkpoint.Verification = "provider-source-changed"
	} else if request.State == "closed" || request.State == "locked" {
		checkpoint.Verification = request.State
	}
	if m.Reviews == nil {
		m.Reviews = map[string]Review{}
	}
	m.Reviews[name] = checkpoint
	if err := e.store.save(m); err != nil {
		return err
	}
	if checkpoint.Verification == "provider-source-changed" {
		return errors.New("forge has not confirmed the published source revision; retry publication")
	}
	return nil
}

// PublishReview publishes changed worktrees and creates or reuses one review per repository.
func (e *Engine) PublishReview(m *Manifest, title, description string) ([]Review, error) {
	repos, err := e.publicationRepositories(m)
	if err != nil {
		return e.ReviewStatus(m), err
	}
	if strings.TrimSpace(title) == "" {
		title = workspaceName(m)
	}
	reviews := make([]reviewPublication, len(repos))
	preflight := childFirstProgress(e.Progress, "preflight review", m.Repositories)
	defer preflight.failActive()
	for i := range repos {
		p := &repos[i]
		preflight.start(p.state.Repository.Name)
		if err := e.publicationLocal(m, p); err != nil {
			return e.ReviewStatus(m), publicationFailure(repos, i, false, err)
		}
		reviews[i], err = e.preflightReview(m, *p)
		if err != nil {
			return e.ReviewStatus(m), publicationFailure(repos, i, false, err)
		}
		preflight.done("validated")
	}
	progress := childFirstProgress(e.Progress, "publish review", m.Repositories)
	defer progress.failActive()
	for i := range repos {
		p := &repos[i]
		progress.start(p.state.Repository.Name)
		if reviews[i].target == "" {
			progress.done("skipped")
			continue
		}
		if err := e.publishReview(m, p, reviews[i], title, description); err != nil {
			return e.ReviewStatus(m), publicationFailure(repos, i, true, err)
		}
		progress.done("review recorded")
	}
	return e.ReviewStatus(m), nil
}

func (e *Engine) PublishReviewPlan(m *Manifest) OperationPlan {
	plan := e.PublishPlan(m)
	plan.Unverified = append(plan.Unverified, "remote target comparison, forge authentication and existing reviews")
	for i := range plan.Steps {
		plan.Steps[i].Effect += " and open or reuse a review if changed"
	}
	return plan
}

func reviewRefreshManifest(m *Manifest) *Manifest {
	if m.State != StateRemoteIntegrated {
		return m
	}
	retry := *m
	retry.State = StateReady
	retry.Reviews = make(map[string]Review, len(m.Reviews))
	for name, review := range m.Reviews {
		retry.Reviews[name] = review
	}
	return &retry
}

func (e *Engine) RefreshReviewsPlan(m *Manifest) OperationPlan {
	plan := OperationPlan{
		Command: "publish", DryRun: true, WorkspaceID: workspaceSelector(m), Workspace: m.Workspace,
		Steps: []PlanStep{}, Blockers: []string{},
	}
	current := reviewRefreshManifest(m)
	if current != m {
		plan.Steps = append(plan.Steps, PlanStep{Phase: "review", Target: m.Workspace, Effect: "suspend cleanup eligibility until remote integration is reverified", Checkpoint: "pending"})
	}
	repos, err := e.publicationRepositories(current)
	if err != nil {
		plan.Blockers = append(plan.Blockers, err.Error())
		return plan
	}
	plan.Unverified = []string{"forge review status and exact source and target revisions"}
	for i := range repos {
		p := &repos[i]
		if err := e.publicationLocal(current, p); err != nil {
			plan.Blockers = append(plan.Blockers, err.Error())
		}
		r := p.state.Repository
		plan.Steps = append(plan.Steps, PlanStep{Phase: "verify review", Repository: r.Name, Target: r.Trunk, Effect: "check remote integration evidence", Checkpoint: "pending"})
	}
	return plan
}

func verifyReview(p changePublication, m *Manifest, review Review, target string) (Review, error) {
	review.IntegratedRevision = ""
	client, err := reviewForge(p)
	if err != nil || client != review.client() || p.state.Repository.Trunk != review.TargetBranch {
		review.Verification = "review-target-changed"
		return review, errors.New("forge project or target trunk differs from the publication checkpoint")
	}
	request, err := client.Get(review.ID, workspaceName(m), review.TargetBranch)
	if err != nil {
		review.State, review.Verification = "unverified", "provider-unverified"
		return review, err
	}
	review.State, review.Verification = request.State, "pending"
	if request.State == "closed" || request.State == "locked" {
		review.Verification = request.State
	}
	name := p.state.Repository.Name
	switch {
	case review.SourceRevision != m.Published[name]:
		review.Verification = "publication-changed"
	case review.SourceRevision != p.sha:
		review.Verification = "local-source-changed"
	case review.SourceRevision != request.SourceRevision:
		review.Verification = "provider-source-changed"
	case request.State == "merged":
		review.Verification = "target-unverified"
		for _, revision := range []string{request.SquashRevision, request.MergeRevision, request.SourceRevision} {
			if reviewCommit(p.state.Path, revision) && reviewAncestor(p.state.Path, revision, target) {
				review.IntegratedRevision, review.Verification = revision, "verified"
				break
			}
		}
	}
	return review, nil
}

// RefreshReviews updates recorded reviews and retains the workspace only after
// proving each managed revision is integrated into its configured remote trunk.
func (e *Engine) RefreshReviews(m *Manifest) ([]Review, error) {
	current := reviewRefreshManifest(m)
	reverification := current != m
	if reverification {
		if m.Origin != e.Root || !workspaceIDPattern.MatchString(m.WorkspaceID) {
			return e.ReviewStatus(m), errors.New("retained remote integration has an invalid workspace identity")
		}
		if err := validateCheckoutRoot(e.Root, "root"); err != nil {
			return e.ReviewStatus(m), err
		}
		// Invalidate eligibility before rechecking. A failed or interrupted refresh
		// keeps all source and target evidence, but cleanup must wait for success.
		if _, err := git(e.Root, "update-ref", "--no-deref", "-d", remoteVerificationRef(m)); err != nil {
			return e.ReviewStatus(m), err
		}
	}
	repos, err := e.publicationRepositories(current)
	if err != nil {
		return e.ReviewStatus(m), err
	}
	if len(m.Reviews) == 0 {
		return e.ReviewStatus(m), nil
	}
	if !workspaceIDPattern.MatchString(m.WorkspaceID) {
		return e.ReviewStatus(m), errors.New("remote cleanup verification requires a workspace ID")
	}
	targets := make([]string, len(repos))
	problems := []error{}
	verified := true
	for i := range repos {
		p := &repos[i]
		r := p.state.Repository
		if err := e.publicationLocal(current, p); err != nil {
			markReviewUnverified(current, r.Name, "local-unverified")
			problems = append(problems, fmt.Errorf("%s: %w", r.Name, err))
			continue
		}
		if reverification && p.sha != p.state.Source {
			markReviewUnverified(current, r.Name, "local-source-changed")
			problems = append(problems, failure("revision-changed", r.Name, fmt.Errorf("repository %s: source changed after remote integration; preserve new work before restoring recorded revision %s", r.Name, p.state.Source)))
			continue
		}
		target, err := reviewTarget(*p)
		if err != nil {
			markReviewUnverified(current, r.Name, "target-unverified")
			problems = append(problems, fmt.Errorf("%s: %w", r.Name, err))
			continue
		}
		targets[i] = target
		if review, ok := current.Reviews[r.Name]; ok {
			review, err = verifyReview(*p, current, review, target)
			current.Reviews[r.Name] = review
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", r.Name, err))
			}
			verified = verified && review.Verification == "verified"
		} else {
			verified = verified && reviewAncestor(p.state.Path, p.sha, target)
		}
	}
	checkpoint := *m
	checkpoint.Reviews = current.Reviews
	if err := e.store.save(&checkpoint); err != nil {
		return e.ReviewStatus(current), err
	}
	m.Reviews = current.Reviews
	if len(problems) > 0 || !verified {
		err := errors.Join(problems...)
		if reverification && err == nil {
			err = failure("integration-unverified", "", errors.New("retained remote integration proof could not be reverified"))
		}
		return e.ReviewStatus(current), err
	}
	for i := range repos {
		p := &repos[i]
		if err := e.publicationLocal(current, p); err != nil {
			return e.ReviewStatus(current), err
		}
		ref := "refs/heads/" + p.state.Repository.Trunk
		actual, err := reviewRemoteHead(*p, ref)
		if err != nil {
			return e.ReviewStatus(m), err
		}
		if actual != targets[i] {
			return e.ReviewStatus(m), fmt.Errorf("repository %s: remote target changed during verification; retry", p.state.Repository.Name)
		}
	}
	// Keep both the original source and the accepted integration reachable,
	// including when a squash made their Git histories independent.
	for i, p := range repos {
		if _, err := git(p.state.Origin, "update-ref", "--no-deref", remoteSourceProofRef(m, p.state), p.sha); err != nil {
			return e.ReviewStatus(m), err
		}
		if _, err := git(p.state.Origin, "update-ref", "--no-deref", remoteProofRef(m, p.state), targets[i]); err != nil {
			return e.ReviewStatus(m), err
		}
	}
	integrated := *current
	integrated.Repositories = append([]RepoState{}, current.Repositories...)
	for i, p := range repos {
		r := &integrated.Repositories[(i+1)%len(repos)]
		r.Source, r.Target, r.Merged = p.sha, targets[i], true
	}
	integrated.Keep, integrated.State = true, StateRemoteIntegrated
	if err := e.store.save(&integrated); err != nil {
		return e.ReviewStatus(m), err
	}
	*m = integrated
	// Publish workspace-wide eligibility last, after every repository and its
	// manifest are durable. This also covers unreviewed repositories.
	if _, err := git(e.Root, "update-ref", "--no-deref", remoteVerificationRef(m), m.Repositories[0].Target); err != nil {
		return e.ReviewStatus(m), err
	}
	return e.ReviewStatus(m), nil
}

func markReviewUnverified(m *Manifest, name, reason string) {
	if review, ok := m.Reviews[name]; ok {
		review.Verification = reason
		review.IntegratedRevision = ""
		m.Reviews[name] = review
	}
}
