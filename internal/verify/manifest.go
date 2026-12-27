package verify

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

var prefixPattern = regexp.MustCompile(`^[A-Z]{3}$`)
var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// LoadManifests validates all manifests and their identities as one rule collection.
func LoadManifests(refs []ManifestRef) ([]Manifest, error) {
	if len(refs) == 0 {
		return nil, fmt.Errorf("no rule sets configured")
	}
	var manifests []Manifest
	codes, names := map[string]bool{}, map[string]bool{}
	for _, ref := range refs {
		if ref.Name == "" || names[ref.Name] {
			return nil, fmt.Errorf("invalid or duplicate rule set name %q", ref.Name)
		}
		names[ref.Name] = true
		raw, err := os.ReadFile(ref.Path)
		if err != nil {
			return nil, fmt.Errorf("rule set %s: %w", ref.Name, err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		var m Manifest
		if err := dec.Decode(&m); err != nil {
			return nil, fmt.Errorf("rule set %s: %w", ref.Name, err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return nil, fmt.Errorf("rule set %s: expected one YAML document", ref.Name)
		}
		if m.Version != 1 || m.Name != ref.Name || !prefixPattern.MatchString(m.Prefix) || len(m.Rules) == 0 {
			return nil, fmt.Errorf("rule set %s: invalid version, name, prefix or empty rules", ref.Name)
		}
		slugs := map[string]bool{}
		for i := range m.Rules {
			r := &m.Rules[i]
			if !regexp.MustCompile(`^`+m.Prefix+`-[0-9]{3,}$`).MatchString(r.Code) || codes[r.Code] {
				return nil, fmt.Errorf("invalid or duplicate rule code %q", r.Code)
			}
			codes[r.Code] = true
			if !slugPattern.MatchString(r.Slug) || slugs[r.Slug] {
				return nil, fmt.Errorf("invalid or duplicate slug %q", r.Slug)
			}
			slugs[r.Slug] = true
			if strings.TrimSpace(r.Description) == "" || (r.Scope != "root" && r.Scope != "children" && r.Scope != "all") {
				return nil, fmt.Errorf("rule %s: invalid description or scope", r.Code)
			}
			if r.Severity == "" {
				r.Severity = "error"
			}
			if r.Severity != "error" && r.Severity != "warning" {
				return nil, fmt.Errorf("rule %s: invalid severity", r.Code)
			}
			if err := ValidateCheck(r.Check); err != nil {
				return nil, fmt.Errorf("rule %s: %w", r.Code, err)
			}
		}
		m.Path = ref.Path
		m.plan, err = loadPythonPlan(m.Name, ref.Path, raw, m.Rules)
		if err != nil {
			return nil, fmt.Errorf("rule set %s: %w", ref.Name, err)
		}
		manifests = append(manifests, m)
	}
	return manifests, nil
}
func (m Manifest) TrustDetails() TrustDetails { return ManifestTrustDetails(m.plan) }
func (m Manifest) Trust() error               { return TrustManifest(m.plan) }
