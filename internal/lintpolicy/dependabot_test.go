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

type workflowStep struct {
	Uses string `yaml:"uses"`
	Run  string `yaml:"run"`
}

type workflowJob struct {
	If          string         `yaml:"if"`
	Permissions map[string]any `yaml:"permissions"`
	Steps       []workflowStep `yaml:"steps"`
}

type workflowFile struct {
	On          map[string]any         `yaml:"on"`
	Permissions any                    `yaml:"permissions"`
	Jobs        map[string]workflowJob `yaml:"jobs"`
}

func (j workflowJob) runScript() string {
	var runs []string
	for _, s := range j.Steps {
		runs = append(runs, s.Run)
	}
	return strings.Join(runs, "\n")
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
		t.Run(name+"/guard", func(t *testing.T) { checkJobGuard(t, job) })
		t.Run(name+"/steps", func(t *testing.T) { checkJobSteps(t, job) })
	}
}

func checkJobGuard(t *testing.T, job workflowJob) {
	t.Helper()
	if !strings.Contains(job.If, "github.actor == 'dependabot[bot]'") {
		t.Errorf("if = %q, want a dependabot[bot] actor guard", job.If)
	}
	if job.Permissions["contents"] != "write" || job.Permissions["pull-requests"] != "write" || len(job.Permissions) != 2 {
		t.Errorf("permissions = %v, want exactly contents and pull-requests write", job.Permissions)
	}
}

func checkJobSteps(t *testing.T, job workflowJob) {
	t.Helper()
	for _, s := range job.Steps {
		if s.Uses != "" && !strings.Contains(s.Uses, "@") {
			t.Errorf("step uses %q is not pinned", s.Uses)
		}
		if _, sha, ok := strings.Cut(s.Uses, "dependabot/fetch-metadata@"); ok && len(sha) < 40 {
			t.Errorf("%q must be pinned to a full commit SHA", s.Uses)
		}
	}
	checkGuardBeforeMerge(t, job.runScript())
}

func checkGuardBeforeMerge(t *testing.T, script string) {
	t.Helper()
	guard, merge := strings.Index(script, "dependabot-auto-merge-guard.sh"), strings.Index(script, "gh pr merge --auto --squash")
	if guard < 0 || merge < 0 || guard > merge {
		t.Errorf("the guard must run before gh pr merge; guard at %d, merge at %d", guard, merge)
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
			dir, names := writeFiles(t, tt.files)
			out, err := runGuard(script, dir, tt.deps, names)
			if got := err == nil; got != tt.ok {
				t.Errorf("eligible = %v, want %v; output: %s", got, tt.ok, out)
			}
			if !tt.ok && !strings.Contains(out, "refusing") {
				t.Errorf("refusal must say why; output: %q", out)
			}
		})
	}
}

func writeFiles(t *testing.T, files map[string]string) (dir string, names []string) {
	t.Helper()
	dir = t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	return dir, names
}

func runGuard(script, dir, deps string, names []string) (string, error) {
	cmd := exec.Command("bash", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "DEPS_JSON="+deps)
	cmd.Stdin = strings.NewReader(strings.Join(names, "\n"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}
