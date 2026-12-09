package lintpolicy

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func readYAML(t *testing.T, rel string, out any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
}

type dependabotGroup struct {
	Patterns        []string `yaml:"patterns"`
	ExcludePatterns []string `yaml:"exclude-patterns"`
	UpdateTypes     []string `yaml:"update-types"`
}

type dependabotConfig struct {
	Updates []struct {
		Ecosystem string                     `yaml:"package-ecosystem"`
		Groups    map[string]dependabotGroup `yaml:"groups"`
	} `yaml:"updates"`
}

func (c dependabotConfig) groups(ecosystem string) map[string]dependabotGroup {
	for _, u := range c.Updates {
		if u.Ecosystem == ecosystem {
			return u.Groups
		}
	}
	return nil
}

// Related modules must move as one PR (#875): a split bump costs one rebase and
// full CI cycle per sibling under the strict up-to-date merge rule.
func TestDependabotGroups(t *testing.T) {
	var cfg dependabotConfig
	readYAML(t, ".github/dependabot.yml", &cfg)

	tests := []struct {
		ecosystem string
		group     string
		patterns  []string
		exclude   []string
		majors    bool
	}{
		{"gomod", "aws-sdk", []string{"github.com/aws/*"}, nil, false},
		{"gomod", "otel", []string{"go.opentelemetry.io/*"}, nil, false},
		{"gomod", "gomod", []string{"*"}, []string{"github.com/aws/*", "go.opentelemetry.io/*"}, false},
		{"github-actions", "codeql-action", []string{"github/codeql-action*"}, nil, true},
		{"github-actions", "artifact-actions", []string{"actions/upload-artifact", "actions/download-artifact"}, nil, true},
		{"github-actions", "actions", []string{"*"}, []string{"github/codeql-action*", "actions/upload-artifact", "actions/download-artifact"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.ecosystem+"/"+tt.group, func(t *testing.T) {
			g, ok := cfg.groups(tt.ecosystem)[tt.group]
			if !ok {
				t.Fatalf("group %q missing", tt.group)
			}
			if !slices.Equal(g.Patterns, tt.patterns) || !slices.Equal(g.ExcludePatterns, tt.exclude) {
				t.Errorf("patterns = %v exclude = %v, want %v / %v", g.Patterns, g.ExcludePatterns, tt.patterns, tt.exclude)
			}
			if got := slices.Contains(g.UpdateTypes, "major"); got != tt.majors {
				t.Errorf("includes major = %v, want %v: only lockstep groups may bundle majors", got, tt.majors)
			}
			if !slices.Contains(g.UpdateTypes, "minor") || !slices.Contains(g.UpdateTypes, "patch") {
				t.Errorf("update-types = %v, want minor and patch", g.UpdateTypes)
			}
		})
	}
}

type workflowFile struct {
	On          map[string]any `yaml:"on"`
	Permissions any            `yaml:"permissions"`
	Jobs        map[string]struct {
		If          string         `yaml:"if"`
		Permissions map[string]any `yaml:"permissions"`
		Steps       []struct {
			Uses string `yaml:"uses"`
			Run  string `yaml:"run"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// The auto-merge workflow runs with write access on bot PRs, so pin its shape.
func TestDependabotAutoMergeWorkflow(t *testing.T) {
	var wf workflowFile
	readYAML(t, ".github/workflows/dependabot-auto-merge.yml", &wf)

	if _, ok := wf.On["pull_request"]; !ok || len(wf.On) != 1 {
		t.Errorf("trigger = %v, want only pull_request (never pull_request_target)", wf.On)
	}
	if wf.Permissions == nil {
		t.Error("top-level permissions missing; default to none and grant per job")
	}
	if len(wf.Jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(wf.Jobs))
	}
	for name, job := range wf.Jobs {
		if !strings.Contains(job.If, "github.actor == 'dependabot[bot]'") {
			t.Errorf("job %s if = %q, want a dependabot[bot] actor guard", name, job.If)
		}
		if job.Permissions["contents"] != "write" || job.Permissions["pull-requests"] != "write" || len(job.Permissions) != 2 {
			t.Errorf("job %s permissions = %v, want exactly contents and pull-requests write", name, job.Permissions)
		}
		var runs string
		for _, s := range job.Steps {
			if s.Uses != "" && !strings.Contains(s.Uses, "@") {
				t.Errorf("step uses %q is not pinned", s.Uses)
			}
			if strings.HasPrefix(s.Uses, "dependabot/fetch-metadata@") && len(s.Uses) < len("dependabot/fetch-metadata@")+40 {
				t.Errorf("%q must be pinned to a full commit SHA", s.Uses)
			}
			runs += s.Run + "\n"
		}
		for _, want := range []string{"dependabot-auto-merge-guard.sh", "gh pr merge --auto --squash"} {
			if !strings.Contains(runs, want) {
				t.Errorf("job %s never runs %q", name, want)
			}
		}
		if strings.Index(runs, "dependabot-auto-merge-guard.sh") > strings.Index(runs, "gh pr merge") {
			t.Error("the guard must run before gh pr merge")
		}
	}
}

func TestDependabotAutoMergeGuard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the guard is a bash script run on ubuntu runners")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", ".github", "scripts", "dependabot-auto-merge-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	patch := `{"updateType":"version-update:semver-patch"}`
	minor := `{"updateType":"version-update:semver-minor"}`
	major := `{"updateType":"version-update:semver-major"}`
	tests := []struct {
		name  string
		deps  string
		files map[string]string
		ok    bool
	}{
		{"patch go bump", "[" + patch + "]", map[string]string{"go.mod": "", "go.sum": ""}, true},
		{"grouped patch and minor", "[" + patch + "," + minor + "]", map[string]string{"go.mod": ""}, true},
		{"action bump in a plain workflow", "[" + patch + "]", map[string]string{".github/workflows/ci.yml": "run: go test"}, true},
		{"major", "[" + major + "]", map[string]string{"go.mod": ""}, false},
		{"one major inside a group", "[" + patch + "," + major + "]", map[string]string{"go.mod": ""}, false},
		{"no dependencies reported", "[]", map[string]string{"go.mod": ""}, false},
		{"release workflow", "[" + patch + "]", map[string]string{".github/workflows/release.yml": "run: echo"}, false},
		{"another workflow that publishes", "[" + patch + "]", map[string]string{".github/workflows/publish.yml": "run: npm publish"}, false},
		{"a source file", "[" + patch + "]", map[string]string{"main.go": ""}, false},
		{"a script", "[" + patch + "]", map[string]string{".github/scripts/dependabot-auto-merge-guard.sh": ""}, false},
		{"no changed files", "[" + patch + "]", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			var names []string
			for name, body := range tt.files {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
				names = append(names, name)
			}
			cmd := exec.Command("bash", script)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "DEPS_JSON="+tt.deps)
			cmd.Stdin = strings.NewReader(strings.Join(names, "\n"))
			out, err := cmd.CombinedOutput()
			if got := err == nil; got != tt.ok {
				t.Errorf("eligible = %v, want %v; output: %s", got, tt.ok, out)
			}
			if !tt.ok && !strings.Contains(string(out), "refusing") {
				t.Errorf("refusal must say why; output: %q", out)
			}
		})
	}
}
