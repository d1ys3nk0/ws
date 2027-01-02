package forge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewsUseProviderAndProject(t *testing.T) {
	tests := []struct {
		name, remote, executable, list, payload, expectedURL string
	}{
		{
			"github", "git@github.com:org/component.git", "gh",
			"repos/org/component/pulls?base=stable&head=org%3Atopic&state=all",
			`{"number":12,"state":"open","head":{"ref":"topic","sha":"abc","repo":{"full_name":"org/component"}},"base":{"ref":"stable","repo":{"full_name":"org/component"}}}`,
			"https://github.com/org/component/pull/12",
		},
		{
			"gitlab", "git@git.example:org/nested/component.git", "glab",
			"projects/org%2Fnested%2Fcomponent/merge_requests?scope=all&source_branch=topic&target_branch=stable",
			`{"iid":12,"state":"opened","source_branch":"topic","target_branch":"stable","source_project_id":23,"target_project_id":23,"sha":"abc"}`,
			"https://git.example/org/nested/component/-/merge_requests/12",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			body := "#!/bin/sh\n" +
				"test \"$1\" = api || exit 5\n" +
				"case \"$2\" in\n" +
				"'" + tt.list + "'*) printf '%s\\n' '[]' ;;\n" +
				"*) test \"$4\" = POST || exit 6\n" +
				"cat > \"$REQUEST_FILE\"\n" +
				"printf '%s\\n' '" + tt.payload + "' ;;\n" +
				"esac\n"
			if err := os.WriteFile(filepath.Join(dir, tt.executable), []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			requestFile := filepath.Join(dir, "request.json")
			t.Setenv("REQUEST_FILE", requestFile)
			client, err := Open(tt.remote)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := client.List("topic", "stable"); err != nil || len(got) != 0 {
				t.Fatalf("list = %+v, %v", got, err)
			}
			got, err := client.Create("topic", "stable", "Workspace title", "Workspace description")
			if err != nil || got.ID != 12 || got.State != "open" || got.URL != tt.expectedURL {
				t.Fatalf("create = %+v, %v", got, err)
			}
			req, err := os.ReadFile(requestFile)
			if err != nil || !strings.Contains(string(req), "Workspace title") || !strings.Contains(string(req), "Workspace description") {
				t.Fatalf("create body = %s, %v", req, err)
			}
		})
	}
}
