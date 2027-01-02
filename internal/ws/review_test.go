package ws

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func reviewFixture(t *testing.T, children int) (*Engine, *Manifest, string) {
	t.Helper()
	e := fixture(t, children)
	m, err := e.Create("review-topic")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("WS_REVIEW_FIXTURES", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	executable := filepath.Join(dir, "gh")
	put(t, executable, `#!/bin/sh
set -eu
test "$1" = api
case "$2" in
repos/acme/*/pulls*)
    repository=${2#repos/acme/}
    repository=${repository%%/*}
    ;;
*) exit 7 ;;
esac
fixture="$WS_REVIEW_FIXTURES/$repository"
case "$4" in
POST)
    printf '%s\n' "$repository" >> "$WS_REVIEW_FIXTURES/creation-events"
    cp "$fixture.create" "$fixture.opened"
    if test -f "$fixture.fail"; then
        printf '%s\n' 'Authorization: secret-from-provider' >&2
        exit 1
    fi
    cat "$fixture.create"
    ;;
GET)
    case "$2" in
       *\?*)
          printf '['
          if test -f "$fixture.opened"; then cat "$fixture.opened"; fi
          printf ']\n'
          ;;
       *)
          if test -f "$fixture.status"; then cat "$fixture.status"; else cat "$fixture.opened"; fi
          ;;
    esac
    ;;
*) exit 8 ;;
esac
`)
	if err := os.Chmod(executable, 0700); err != nil {
		t.Fatal(err)
	}
	for _, r := range m.Repositories {
		remote := mustGit(t, r.Path, "remote", "get-url", "origin")
		destination := "https://github.com/acme/" + r.Repository.Name + ".git"
		mustGit(t, r.Path, "config", "url."+remote+".insteadOf", destination)
		mustGit(t, r.Path, "remote", "set-url", "--push", "origin", destination)
	}
	return e, m, dir
}

func githubReviewFixture(m *Manifest, r RepoState, sha, state, integrated string) string {
	project := "acme/" + r.Repository.Name
	return fmt.Sprintf(`{"number":12,"state":%q,"merged":%t,"merge_commit_sha":%q,"head":{"ref":%q,"sha":%q,"repo":{"full_name":%q}},"base":{"ref":%q,"repo":{"full_name":%q}}}`,
		state, integrated != "", integrated, m.Name, sha, project, r.Repository.Trunk, project)
}

func TestReviewPublicationResumesAfterProviderFailure(t *testing.T) {
	e, m, dir := reviewFixture(t, 2)
	for _, r := range m.Repositories {
		commitFile(t, r.Path, "review.txt", "reviewed work")
		sha := mustGit(t, r.Path, "rev-parse", "HEAD")
		put(t, filepath.Join(dir, r.Repository.Name+".create"), githubReviewFixture(m, r, sha, "open", ""))
	}
	put(t, filepath.Join(dir, "repo1.fail"), "")
	if rows, err := e.PublishReview(m, "Review title", "Review text"); err == nil || strings.Contains(err.Error(), "secret-from-provider") || len(rows) != 1 || rows[0].Repository != "repo0" {
		t.Fatalf("partial review result = %+v, %v", rows, err)
	}
	rootRemote := mustGit(t, e.Root, "remote", "get-url", "origin")
	if got := mustGit(t, e.Root, "ls-remote", rootRemote, "refs/heads/"+m.Name); got != "" {
		t.Fatalf("root published before child review failure: %s", got)
	}
	if err := os.Remove(filepath.Join(dir, "repo1.fail")); err != nil {
		t.Fatal(err)
	}
	reopened, err := e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := e.PublishReview(reopened, "Review title", "Review text"); err != nil || len(rows) != 3 {
		t.Fatalf("retry result = %+v, %v", rows, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "creation-events"))
	if err != nil || string(b) != "repo0\nrepo1\nroot\n" {
		t.Fatalf("creation attempts = %q, %v", b, err)
	}
	if reopened.State != StateReady {
		t.Fatalf("publication changed lifecycle to %s", reopened.State)
	}
}

func TestRemoteSquashVerificationRequiresExactPublishedSource(t *testing.T) {
	e, m, dir := reviewFixture(t, 1)
	r := m.Repositories[0]
	remote := mustGit(t, r.Path, "remote", "get-url", "origin")
	commitFile(t, r.Path, "feature.txt", "reviewed content")
	source := mustGit(t, r.Path, "rev-parse", "HEAD")
	put(t, filepath.Join(dir, "root.create"), githubReviewFixture(m, r, source, "open", ""))
	if _, err := e.PublishReview(m, "", ""); err != nil {
		t.Fatal(err)
	}
	if rows, err := e.RefreshReviews(m); err != nil || m.State != StateReady || len(rows) != 1 || rows[0].State != "open" {
		t.Fatalf("pending result = %+v, %s, %v", rows, m.State, err)
	}
	if err := os.Remove(filepath.Join(dir, "root.opened")); err != nil {
		t.Fatal(err)
	}
	if rows, err := e.RefreshReviews(m); err == nil || m.State != StateReady || len(rows) != 1 || rows[0].Verification != "provider-unverified" {
		t.Fatalf("unavailable result = %+v, %s, %v", rows, m.State, err)
	}
	put(t, filepath.Join(dir, "root.status"), githubReviewFixture(m, r, source, "closed", ""))
	if rows, err := e.RefreshReviews(m); err != nil || m.State != StateReady || len(rows) != 1 || rows[0].State != "closed" {
		t.Fatalf("closed result = %+v, %s, %v", rows, m.State, err)
	}

	server := filepath.Join(t.TempDir(), "server")
	mustGit(t, r.Origin, "clone", remote, server)
	mustGit(t, server, "fetch", "origin", "refs/heads/"+m.Name)
	mustGit(t, server, "merge", "--squash", "FETCH_HEAD")
	mustGit(t, server, "commit", "-m", "Squash on forge")
	squash := mustGit(t, server, "rev-parse", "HEAD")
	mustGit(t, server, "push", "origin", "HEAD:refs/heads/"+r.Repository.Trunk)
	put(t, filepath.Join(dir, "root.status"), githubReviewFixture(m, r, r.Base, "closed", squash))
	if rows, err := e.RefreshReviews(m); err != nil || m.State != StateReady || len(rows) != 1 || rows[0].Verification != "provider-source-changed" {
		t.Fatalf("wrong-source merge result = %+v, %s, %v", rows, m.State, err)
	}
	put(t, filepath.Join(dir, "root.status"), githubReviewFixture(m, r, source, "closed", squash))
	commitFile(t, r.Path, "new.txt", "unpublished")
	if _, err := e.RefreshReviews(m); err != nil || m.State != StateReady {
		t.Fatalf("new local commits became cleanup eligible, state %s, error %v", m.State, err)
	}
	// Restore the fixture to the published source after exercising the newer-HEAD blocker.
	mustGit(t, r.Path, "reset", "--hard", source)
	if _, err := e.RefreshReviews(m); err != nil || m.State != StateRemoteIntegrated {
		t.Fatalf("remote squash was not verified, state %s, error %v", m.State, err)
	}
	if mustGit(t, r.Origin, "rev-parse", "HEAD") != r.Base {
		t.Fatal("remote verification advanced the canonical local trunk")
	}
	mustGit(t, r.Origin, "update-ref", "-d", remoteProofRef(m, &r))
	mustGit(t, r.Origin, "update-ref", "-d", remoteSourceProofRef(m, &r))
	if plan := e.CleanupPlan(m); len(plan.Blockers) == 0 {
		t.Fatal("cleanup accepted missing remote proof")
	}
	if _, err := e.RefreshReviews(m); err != nil {
		t.Fatalf("reverification did not restore proof: %v", err)
	}
	if plan := e.CleanupPlan(m); len(plan.Blockers) != 0 {
		t.Fatalf("verified integration does not permit cleanup: %+v", plan.Blockers)
	}
	const siblingRef = "refs/heads/proof-check-sibling"
	mustGit(t, r.Origin, "update-ref", siblingRef, squash)
	mustGit(t, r.Origin, "symbolic-ref", remoteVerificationRef(m), siblingRef)
	if len(e.CleanupPlan(m).Blockers) == 0 {
		t.Fatal("symbolic ref passed as direct verification evidence")
	}
	if _, err := e.RefreshReviews(m); err != nil {
		t.Fatalf("could not restore direct verification ref: %v", err)
	}
	if got := mustGit(t, r.Origin, "rev-parse", siblingRef); got != squash {
		t.Fatal("updating private verification modified an unrelated branch")
	}
	mustGit(t, remote, "update-ref", "refs/heads/"+r.Repository.Trunk, r.Base, squash)
	if plan := e.RefreshReviewsPlan(m); len(plan.Blockers) != 0 || len(plan.Unverified) == 0 {
		t.Fatalf("refresh preview did not plan live re-verification: %+v", plan)
	}
	if plan := e.CleanupPlan(m); len(plan.Blockers) != 0 {
		t.Fatalf("refresh preview revoked a checkpoint: %+v", plan.Blockers)
	}
	if _, err := e.RefreshReviews(m); err == nil {
		t.Fatal("explicit refresh accepted a rewritten target")
	}
	reloaded, err := e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Repositories[0].Source != source || len(e.CleanupPlan(reloaded).Blockers) == 0 {
		t.Fatal("failed remote verification lost the frozen revision or left cleanup authorized")
	}
	if err := e.Cleanup(reloaded); err == nil {
		t.Fatal("rewritten target still authorized cleanup")
	}
	mustGit(t, remote, "update-ref", "refs/heads/"+r.Repository.Trunk, squash, r.Base)
	if _, err := e.RefreshReviews(reloaded); err != nil {
		t.Fatalf("valid restored target did not reauthorize cleanup: %v", err)
	}
	child := m.Repositories[1]
	childRemote := mustGit(t, child.Origin, "remote", "get-url", "origin")
	childRef := "refs/heads/" + child.Repository.Trunk
	mustGit(t, childRemote, "update-ref", "-d", childRef, child.Base)
	if rows, err := e.RefreshReviews(reloaded); err == nil || len(rows) != 1 || rows[0].Verification != "verified" {
		t.Fatalf("missing unreviewed target result = %+v, %v", rows, err)
	}
	if len(e.CleanupPlan(reloaded).Blockers) == 0 {
		t.Fatal("verified individual review authorized cleanup with an unverified repository")
	}
	mustGit(t, childRemote, "update-ref", childRef, child.Base)
	if _, err := e.RefreshReviews(reloaded); err != nil {
		t.Fatalf("restored unchanged target did not reauthorize cleanup: %v", err)
	}
	if err := e.Cleanup(reloaded); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.Path); !os.IsNotExist(err) {
		t.Fatalf("cleanup retained workspace directory: %v", err)
	}
	refs := mustGit(t, r.Origin, "for-each-ref", "--points-at", source, "--format=%(refname)", "refs/ws")
	if refs == "" {
		t.Fatal("cleanup removed the published source without retaining a private ref")
	}
}

func TestReviewPublicationSkipsUnchangedRepository(t *testing.T) {
	e, m, dir := reviewFixture(t, 0)
	if rows, err := e.PublishReview(m, "", ""); err != nil || len(rows) != 0 {
		t.Fatalf("unchanged review result = %+v, %v", rows, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "creation-events")); !os.IsNotExist(err) {
		t.Fatalf("provider created an empty review: %v", err)
	}
	remote := mustGit(t, e.Root, "remote", "get-url", "origin")
	if got := mustGit(t, e.Root, "ls-remote", remote, "refs/heads/"+m.Name); got != "" {
		t.Fatalf("unchanged repository published: %s", got)
	}
}
