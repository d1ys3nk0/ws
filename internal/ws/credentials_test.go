package ws

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const credentialFixtureURL = "https://fixture-user:fixture-password@example.test/acme/workspace.git?access_token=fixture-query#fixture-fragment"

func assertCredentialRedaction(t *testing.T, data string) {
	t.Helper()
	for _, secret := range []string{"fixture-user", "fixture-password", "fixture-query", "fixture-fragment"} {
		if strings.Contains(data, secret) {
			t.Errorf("output includes credential fixture marker %q", secret)
		}
	}
}

func TestCredentialBearingOriginIsRedactedWithoutLosingDriftDetection(t *testing.T) {
	e := fixture(t, 0)
	mustGit(t, e.Root, "remote", "set-url", "origin", credentialFixtureURL)
	m, err := e.Create("credential-state")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.store.dir, m.WorkspaceID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertCredentialRedaction(t, string(data))
	if !strings.Contains(string(data), "https://example.test/acme/workspace.git") {
		t.Fatal("manifest lost the nonsecret origin location")
	}
	changed := strings.Replace(credentialFixtureURL, "fixture-query", "fixture-query-changed", 1)
	mustGit(t, e.Root, "remote", "set-url", "origin", changed)
	if got := e.ConfigurationDrift(m); len(got) == 0 {
		t.Fatal("changed URL parameters escaped drift detection")
	}
	if _, err := e.AdoptConfiguration(m.WorkspaceID, e.Root); err == nil {
		t.Fatal("adoption accepted an origin change hidden by redaction")
	}
}

func TestLegacyCredentialBearingManifestIsReadAndRedactedOnMutation(t *testing.T) {
	e := fixture(t, 0)
	mustGit(t, e.Root, "remote", "set-url", "origin", credentialFixtureURL)
	m, err := e.Create("legacy-credential-state")
	if err != nil {
		t.Fatal(err)
	}
	p := persisted(m)
	record := RecordedRepository{Repository: p.Recorded[0].Repository, Runners: p.Recorded[0].Runners, Hooks: p.Recorded[0].Hooks}
	record.Repository.URL = credentialFixtureURL
	record.Fingerprint = fingerprint(record)
	p.Recorded[0] = record
	path := filepath.Join(e.store.dir, m.WorkspaceID+".json")
	legacy, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.ConfigurationDrift(loaded); len(got) != 0 {
		t.Fatalf("legacy manifest caused unexpected drift: %v", got)
	}
	cached, err := json.Marshal(loaded.Recorded)
	if err != nil {
		t.Fatal(err)
	}
	assertCredentialRedaction(t, string(cached))
	onDisk, err := os.ReadFile(path)
	if err != nil || string(onDisk) != string(legacy) {
		t.Fatal("read-only selection rewrote the legacy manifest")
	}
	if _, err := e.AdoptConfiguration(m.WorkspaceID, e.Root); err != nil {
		t.Fatal(err)
	}
	cleaned, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertCredentialRedaction(t, string(cleaned))
}

func TestGitErrorsAndSnapshotURLsRedactFixtureCredentials(t *testing.T) {
	e := fixture(t, 0)
	mustGit(t, e.Root, "remote", "set-url", "origin", credentialFixtureURL)
	_, err := git(e.Root, "ws-nonexistent-git-command", credentialFixtureURL)
	if err == nil {
		t.Fatal("expected Git command failure")
	}
	assertCredentialRedaction(t, err.Error())
	expected := Repository{Name: "root", URL: "https://example.test/acme/different.git?token=fixture-query"}
	if err := validateOriginURL(e.Root, expected, ""); err == nil {
		t.Fatal("accepted origin mismatch")
	} else {
		assertCredentialRedaction(t, err.Error())
	}
	malformed := strings.Replace(credentialFixtureURL, "workspace.git", "workspace%zz.git", 1)
	assertCredentialRedaction(t, portableURL(malformed))
}

func TestCredentiallessGitAccountRemainsInRecordedOrigin(t *testing.T) {
	e := fixture(t, 0)
	const origin = "ssh://git@example.test/acme/workspace.git"
	mustGit(t, e.Root, "remote", "set-url", "origin", origin)
	m, err := e.Create("git-account")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.store.dir, m.WorkspaceID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), origin) {
		t.Fatal("repository origin lost its credentialless Git account")
	}
}
