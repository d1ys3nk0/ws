// Package forge adapts authenticated provider CLIs to Workspace Steward's review workflow.
package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	Provider string
	Scheme   string
	Host     string
	Project  string
}

type Request struct {
	ID             int
	URL            string
	State          string
	SourceRevision string
	MergeRevision  string
	SquashRevision string
}

var (
	projectSegment = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	hostName       = regexp.MustCompile(`^[a-zA-Z0-9.-]+(:[0-9]+)?$`)
)

func Open(remote string) (Client, error) {
	if !strings.Contains(remote, "://") {
		host, path, ok := strings.Cut(remote, ":")
		if _, hostname, hasUser := strings.Cut(host, "@"); hasUser {
			host = hostname
		}
		if !ok || strings.HasPrefix(path, "/") {
			return Client{}, errors.New("review requires a GitHub or GitLab origin")
		}
		remote = "https://" + host + "/" + path
	}
	parsed, err := url.Parse(remote)
	if err != nil || parsed.Host == "" || parsed.ForceQuery || parsed.RawQuery != "" || parsed.Fragment != "" {
		return Client{}, errors.New("review requires a GitHub or GitLab origin without URL query or fragment")
	}
	host, scheme := parsed.Host, parsed.Scheme
	switch parsed.Scheme {
	case "ssh":
		host, scheme = parsed.Hostname(), "https"
	case "http", "https":
		if parsed.Hostname() == "github.com" && parsed.Port() == "443" {
			host = parsed.Hostname()
		}
	default:
		return Client{}, errors.New("review uses an unsupported forge URL scheme")
	}

	project := strings.TrimSuffix(strings.Trim(parsed.Path, "/"), ".git")
	parts := strings.Split(project, "/")
	if !hostName.MatchString(host) || len(parts) < 2 {
		return Client{}, errors.New("review origin requires a forge hostname and namespaced project")
	}
	for _, part := range parts {
		if part == "." || part == ".." || !projectSegment.MatchString(part) {
			return Client{}, errors.New("review origin contains an unsupported project path")
		}
	}
	client := Client{Provider: "gitlab", Scheme: scheme, Host: strings.ToLower(host), Project: project}
	if client.Host == "github.com" {
		if len(parts) != 2 {
			return Client{}, errors.New("GitHub review origin requires an owner and repository")
		}
		client.Provider = "github"
		client.Scheme = "https"
		client.Project = strings.ToLower(project)
	}
	return client, nil
}

func (c Client) executable() string {
	if c.Provider == "github" {
		return "gh"
	}
	return "glab"
}

func (c Client) Available() error {
	if _, err := exec.LookPath(c.executable()); err != nil {
		return fmt.Errorf("%s reviews require the authenticated %s CLI", c.Provider, c.executable())
	}
	return nil
}

func (c Client) endpoint() string {
	if c.Provider == "github" {
		return "repos/" + c.Project + "/pulls"
	}
	return "projects/" + url.PathEscape(c.Project) + "/merge_requests"
}

func (c Client) URL(id int) string {
	suffix := "/-/merge_requests/"
	if c.Provider == "github" {
		suffix = "/pull/"
	}
	return c.Scheme + "://" + c.Host + "/" + c.Project + suffix + strconv.Itoa(id)
}

func (c Client) api(operation, method, endpoint string, payload map[string]string, result any) error {
	if err := c.Available(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	args := []string{"api", endpoint, "--method", method, "--hostname", c.Host}
	var input []byte
	if payload != nil {
		var err error
		input, err = json.Marshal(payload)
		if err != nil {
			return err
		}
		args = append(args, "--input", "-")
	}
	cmd := exec.CommandContext(ctx, c.executable(), args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GLAB_PROMPT_DISABLED=1", "GH_DEBUG=", "GLAB_DEBUG_HTTP=")
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		// Provider output may contain authorization headers, remote URLs, and user content.
		return fmt.Errorf("%s review %s failed; verify %s authentication, permissions, and connectivity", c.Provider, operation, c.executable())
	}
	if err := json.Unmarshal(output, result); err != nil {
		return fmt.Errorf("%s review %s returned invalid data", c.Provider, operation)
	}
	return nil
}

type githubBranch struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

type reviewResponse struct {
	Number          int          `json:"number"`
	Head            githubBranch `json:"head"`
	Base            githubBranch `json:"base"`
	Merged          bool         `json:"merged"`
	MergedAt        *string      `json:"merged_at"`
	IID             int          `json:"iid"`
	SHA             string       `json:"sha"`
	SourceBranch    string       `json:"source_branch"`
	TargetBranch    string       `json:"target_branch"`
	SourceProjectID int          `json:"source_project_id"`
	TargetProjectID int          `json:"target_project_id"`
	State           string       `json:"state"`
	MergeCommitSHA  string       `json:"merge_commit_sha"`
	SquashCommitSHA string       `json:"squash_commit_sha"`
}

func (c Client) request(raw reviewResponse, source, target string) (Request, bool) {
	state, id, revision := raw.State, raw.IID, raw.SHA
	if c.Provider == "github" {
		if !strings.EqualFold(raw.Head.Repo.FullName, c.Project) || !strings.EqualFold(raw.Base.Repo.FullName, c.Project) ||
			raw.Head.Ref != source || raw.Base.Ref != target {
			return Request{}, false
		}
		id, revision = raw.Number, raw.Head.SHA
		if raw.Merged || raw.MergedAt != nil {
			state = "merged"
		}
	} else if raw.SourceProjectID <= 0 || raw.SourceProjectID != raw.TargetProjectID ||
		raw.SourceBranch != source || raw.TargetBranch != target {
		return Request{}, false
	}
	if state == "opened" {
		state = "open"
	}
	if id <= 0 || state != "open" && state != "closed" && state != "merged" && state != "locked" {
		return Request{}, false
	}
	return Request{ID: id, URL: c.URL(id), State: state, SourceRevision: revision, MergeRevision: raw.MergeCommitSHA, SquashRevision: raw.SquashCommitSHA}, true
}

func (c Client) List(source, target string) ([]Request, error) {
	query := url.Values{}
	if c.Provider == "github" {
		query.Set("state", "all")
		query.Set("head", strings.SplitN(c.Project, "/", 2)[0]+":"+source)
		query.Set("base", target)
	} else {
		query.Set("scope", "all")
		query.Set("source_branch", source)
		query.Set("target_branch", target)
	}
	requests := []Request{}
	for page := 1; ; page++ {
		endpoint := c.endpoint() + "?" + query.Encode() + "&per_page=100&page=" + strconv.Itoa(page)
		var batch []reviewResponse
		if err := c.api("lookup", "GET", endpoint, nil, &batch); err != nil {
			return nil, err
		}
		for _, raw := range batch {
			if request, ok := c.request(raw, source, target); ok {
				requests = append(requests, request)
			}
		}
		if len(batch) < 100 {
			return requests, nil
		}
	}
}

func (c Client) Get(id int, source, target string) (Request, error) {
	var raw reviewResponse
	if err := c.api("status", "GET", c.endpoint()+"/"+strconv.Itoa(id), nil, &raw); err != nil {
		return Request{}, err
	}
	request, ok := c.request(raw, source, target)
	if !ok || request.ID != id {
		return Request{}, fmt.Errorf("%s review does not match the recorded project and branches", c.Provider)
	}
	return request, nil
}

func (c Client) Create(source, target, title, description string) (Request, error) {
	fields := map[string]string{"title": title}
	if c.Provider == "github" {
		fields["head"], fields["base"], fields["body"] = source, target, description
	} else {
		fields["source_branch"], fields["target_branch"], fields["description"] = source, target, description
	}
	var raw reviewResponse
	if err := c.api("creation", "POST", c.endpoint(), fields, &raw); err != nil {
		return Request{}, err
	}
	request, ok := c.request(raw, source, target)
	if !ok {
		return Request{}, fmt.Errorf("%s review creation returned inconsistent data; retry to look up the request", c.Provider)
	}
	return request, nil
}
