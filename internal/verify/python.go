package verify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	pythonTimeout     = 30 * time.Second
	pythonPipeGrace   = time.Second
	pythonSourceLimit = 4 << 20
	pythonOutputLimit = 4 << 20
	pythonStderrLimit = 8 << 10
)

// The first line carries the reviewed bytes. After the launcher reads it, the
// rule receives the versioned context as ordinary JSON on standard input.
const pythonLauncher = `import base64
import sys
source = base64.b64decode(sys.stdin.readline().rstrip('\n'), validate=True)
filename = sys.argv[1]
sys.argv = [filename]
exec(compile(source, filename, "exec"), {"__name__": "__main__"})
`

type pythonPlan struct {
	name    string
	details TrustDetails
	sources map[string][]byte
}

func loadPythonPlan(name, manifestPath string, manifestBytes []byte, rules []Rule) (*pythonPlan, error) {
	plan := &pythonPlan{
		name: name,
		details: TrustDetails{
			Source:  manifestPath,
			Scripts: []string{},
		},
		sources: make(map[string][]byte),
	}
	external := make(map[string][]byte)
	var root *os.Root
	for _, rule := range rules {
		check := rule.Check
		if check.Type != "python" {
			continue
		}
		if check.Path == "" {
			plan.sources[rule.Code] = []byte(check.Script)
			continue
		}
		content, loaded := external[check.Path]
		if !loaded {
			if root == nil {
				var err error
				root, err = os.OpenRoot(filepath.Dir(manifestPath))
				if err != nil {
					return nil, fmt.Errorf("open manifest directory: %w", err)
				}
				defer root.Close()
			}
			var err error
			content, err = readPythonSource(root, check.Path)
			if err != nil {
				return nil, fmt.Errorf("%s: read Python script %q: %w", rule.Code, check.Path, err)
			}
			external[check.Path] = content
			plan.details.Scripts = append(plan.details.Scripts, check.Path)
		}
		plan.sources[rule.Code] = content
	}

	// Length framing keeps record boundaries unambiguous. Relative names make
	// the digest independent of the checkout that supplied the reviewed bytes.
	digest := sha256.New()
	add := func(content []byte) {
		digest.Write(binary.BigEndian.AppendUint64(nil, uint64(len(content))))
		digest.Write(content)
	}
	add([]byte("ws-python-trust-v1"))
	add(manifestBytes)
	sort.Strings(plan.details.Scripts)
	for _, path := range plan.details.Scripts {
		add([]byte(path))
		add(external[path])
	}
	plan.details.Digest = hex.EncodeToString(digest.Sum(nil))
	return plan, nil
}

func readPythonSource(root *os.Root, path string) ([]byte, error) {
	if path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\\:\x00") {
		return nil, errors.New("expected a manifest-relative script path")
	}
	// A replacement FIFO must fail the regular-file check without blocking
	// the verifier before it can inspect the opened descriptor.
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, pythonSourceLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > pythonSourceLimit {
		return nil, fmt.Errorf("script exceeds %d bytes", pythonSourceLimit)
	}
	return data, nil
}

func ManifestTrustDetails(plan *pythonPlan) TrustDetails {
	details := plan.details
	details.Scripts = append([]string{}, details.Scripts...)
	return details
}

func TrustManifest(plan *pythonPlan) error {
	path, err := pythonTrustPath(plan.name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".trust-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(plan.details.Digest + "\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func RevokeManifest(name string) error {
	path, err := pythonTrustPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func pythonTrustPath(name string) (string, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(config) {
		return "", errors.New("user configuration directory must be absolute")
	}
	// Encode the name so no manifest-controlled component can become a path,
	// collide on case-insensitive filesystems, or select a reserved filename.
	key := sha256.Sum256([]byte(name))
	return filepath.Join(config, "ws", "rules-trust", hex.EncodeToString(key[:])), nil
}

func requirePythonTrust(plan *pythonPlan) error {
	path, err := pythonTrustPath(plan.name)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read Python trust: %w", err)
	}
	if string(data) != plan.details.Digest+"\n" {
		return fmt.Errorf("rule set %q is untrusted at digest %s; review its manifest and scripts, then run ws rules trust %s", plan.name, plan.details.Digest, plan.name)
	}
	return nil
}

func RunPython(ctx context.Context, plan *pythonPlan, input PythonContext) ([]Finding, error) {
	if plan == nil {
		return nil, errors.New("missing Python script snapshot")
	}
	source, ok := plan.sources[input.Rule.Code]
	if !ok {
		return nil, fmt.Errorf("missing Python script snapshot for %s", input.Rule.Code)
	}
	if err := requirePythonTrust(plan); err != nil {
		return nil, err
	}
	input.Version = 1
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("encode Python context: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, pythonTimeout)
	defer cancel()
	// Isolated startup disables workspace modules, user site packages, and
	// PYTHONPATH. External rules can use the standard library.
	cmd := exec.CommandContext(ctx, "python3", "-I", "-S", "-X", "utf8", "-c", pythonLauncher, "<ws rule "+input.Rule.Code+">")
	cmd.Dir = input.Repository.Path
	cmd.Stdin = io.MultiReader(strings.NewReader(base64.StdEncoding.EncodeToString(source)+"\n"), bytes.NewReader(payload))
	cmd.WaitDelay = pythonPipeGrace
	stdout := pythonOutput{limit: pythonOutputLimit}
	stderr := pythonOutput{limit: pythonStderrLimit}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("Python execution: %w", ctx.Err())
		}
		if message := strings.TrimSpace(stderr.buffer.String()); message != "" {
			return nil, fmt.Errorf("Python execution: %w: %s", err, message)
		}
		return nil, fmt.Errorf("Python execution (requires python3 on PATH): %w", err)
	}
	if stdout.exceeded {
		return nil, fmt.Errorf("Python findings exceed %d bytes", pythonOutputLimit)
	}
	return decodePythonFindings(stdout.buffer.Bytes())
}

type pythonOutput struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (out *pythonOutput) Write(data []byte) (int, error) {
	remaining := out.limit - out.buffer.Len()
	if len(data) > remaining {
		out.exceeded = true
	}
	out.buffer.Write(data[:min(len(data), remaining)])
	return len(data), nil
}

func decodePythonFindings(data []byte) ([]Finding, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var findings []Finding
	if err := decoder.Decode(&findings); err != nil {
		return nil, fmt.Errorf("invalid Python findings: %w", err)
	}
	if findings == nil {
		return nil, errors.New("invalid Python findings: expected a JSON array")
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid Python findings: unexpected data after array")
	}
	for i, finding := range findings {
		if strings.TrimSpace(finding.Message) == "" {
			return nil, fmt.Errorf("Python finding %d requires a message", i+1)
		}
		if finding.Line < 0 || finding.Column < 0 || (finding.Column > 0 && finding.Line == 0) {
			return nil, fmt.Errorf("Python finding %d has an invalid line or column", i+1)
		}
	}
	return findings, nil
}
