package verify

// ManifestRef identifies one configured rule set.
type ManifestRef struct{ Name, Path string }
type Manifest struct {
	Version     int    `yaml:"version" json:"version"`
	Name        string `yaml:"name" json:"name"`
	Prefix      string `yaml:"prefix" json:"prefix"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Rules       []Rule `yaml:"rules" json:"rules"`
	Path        string `yaml:"-" json:"path"`
	plan        *pythonPlan
}
type Rule struct {
	Code        string `yaml:"code" json:"code"`
	Slug        string `yaml:"slug" json:"slug"`
	Description string `yaml:"description" json:"description"`
	Docs        string `yaml:"docs,omitempty" json:"docs,omitempty"`
	Scope       string `yaml:"scope" json:"scope"`
	Severity    string `yaml:"severity,omitempty" json:"severity"`
	Check       Check  `yaml:"check" json:"check"`
}
type Check struct {
	Type    string   `yaml:"type" json:"type"`
	Kind    string   `yaml:"kind,omitempty" json:"kind,omitempty"`
	Pattern string   `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	Path    string   `yaml:"path,omitempty" json:"path,omitempty"`
	Script  string   `yaml:"script,omitempty" json:"script,omitempty"`
	Paths   []string `yaml:"paths,omitempty" json:"paths,omitempty"`
	Include []string `yaml:"include,omitempty" json:"include,omitempty"`
	Exclude []string `yaml:"exclude,omitempty" json:"exclude,omitempty"`
	Lines   []string `yaml:"lines,omitempty" json:"lines,omitempty"`
}
type Target struct {
	Name         string   `json:"name"`
	Path         string   `json:"path"`
	RelativePath string   `json:"relative_path"`
	Root         bool     `json:"root"`
	Available    bool     `json:"available"`
	Boundaries   []string `json:"boundaries,omitempty"`
}
type Finding struct {
	Path        string `json:"path"`
	Message     string `json:"message"`
	Line        int    `json:"line,omitempty"`
	Column      int    `json:"column,omitempty"`
	Remediation string `json:"remediation,omitempty"`
}
type Diagnostic struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"`
	Repository string `json:"repository"`
	Finding
}
type Exception struct {
	Code   string `yaml:"code" json:"code"`
	Path   string `yaml:"path" json:"path"`
	Reason string `yaml:"reason" json:"reason"`
}
type PythonContext struct {
	Version       int      `json:"version"`
	WorkspaceRoot string   `json:"workspace_root"`
	Repositories  []Target `json:"repositories"`
	Selected      []Target `json:"selected"`
	Repository    Target   `json:"repository"`
	Rule          Rule     `json:"rule"`
}
type TrustDetails struct {
	Source  string   `json:"source"`
	Digest  string   `json:"digest"`
	Scripts []string `json:"scripts"`
}
type Request struct {
	WorkspaceRoot  string
	Manifests      []Manifest
	Repositories   []Target
	Selected       []Target
	Select, Ignore []string
	Exceptions     []Exception
}
type Result struct {
	Findings    []Diagnostic `json:"findings"`
	Exceptions  []Diagnostic `json:"exceptions"`
	Unavailable []Target     `json:"unavailable"`
	Unselected  []Target     `json:"unselected"`
	Evaluated   int          `json:"evaluated"`
	Errors      []string     `json:"errors"`
}
