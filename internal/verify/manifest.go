package verify

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"syscall"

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
		file, err := os.OpenFile(ref.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, fmt.Errorf("rule set %s: %w", ref.Name, err)
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			return nil, fmt.Errorf("rule set %s: manifest must be a regular file", ref.Name)
		}
		raw, err := io.ReadAll(io.LimitReader(file, 4<<20+1))
		file.Close()
		if err != nil || len(raw) > 4<<20 {
			return nil, fmt.Errorf("rule set %s: manifest cannot be read or exceeds size limit", ref.Name)
		}
		var node yaml.Node
		if err := yaml.Unmarshal(raw, &node); err != nil {
			return nil, err
		}
		if err := validateCheckNodes(&node); err != nil {
			return nil, err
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

// validateCheckNodes preserves field presence so empty parameters cannot bypass strict validation.
func validateCheckNodes(node *yaml.Node) error {
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == "check" && node.Content[i+1].Kind == yaml.MappingNode {
				c := node.Content[i+1]
				fields := map[string]bool{}
				for j := 0; j+1 < len(c.Content); j += 2 {
					k, v := c.Content[j].Value, c.Content[j+1]
					fields[k] = true
					if (v.Kind == yaml.ScalarNode && (v.Value == "" || v.Tag == "!!null")) || (v.Kind == yaml.SequenceNode && len(v.Content) == 0) {
						return fmt.Errorf("check parameter %s must not be empty", k)
					}
				}
				if fields["path"] && fields["script"] {
					return fmt.Errorf("check cannot specify both path and script")
				}
			}
		}
	}
	for _, c := range node.Content {
		if err := validateCheckNodes(c); err != nil {
			return err
		}
	}
	return nil
}
