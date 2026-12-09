// Package lintpolicy holds repository-wide checks on lint suppressions that
// golangci-lint cannot express itself.
package lintpolicy

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The standalone gosec CI job reads only #nosec, so #nosec is the one
// supported gosec suppression; golangci-lint's gosec honors it too.
var (
	nolintGosec = regexp.MustCompile(`//\s*nolint\b[^\n]*\bgosec\b`)
	nosec       = regexp.MustCompile(`#nosec\b`)
	nosecValid  = regexp.MustCompile(`#nosec G\d{3}(,G\d{3})* \S`)
)

// violation reports why a source line breaks the suppression policy, or "".
func violation(line string) string {
	switch {
	case nolintGosec.MatchString(line):
		return "use `#nosec G### -- reason` for gosec, not //nolint:gosec"
	case nosec.MatchString(line) && !nosecValid.MatchString(line):
		return "#nosec needs a rule ID and a reason: `#nosec G### -- reason`"
	}
	return ""
}

func TestViolation(t *testing.T) {
	tests := []struct {
		name string
		line string
		want bool
	}{
		{"plain code", "x := 1", false},
		{"nosec with id and reason", "f() // #nosec G404 -- jitter, not security", false},
		{"nosec multiple ids", "f() // #nosec G104,G304 -- best effort", false},
		{"nosec without id", "f() // #nosec -- reason", true},
		{"nosec without reason", "f() // #nosec G404", true},
		{"nolint gosec", "f() //nolint:gosec // reason", true},
		{"dual syntax", "f() // #nosec G404 -- reason //nolint:gosec", true},
		{"nolint other linter", "//nolint:dupl // reason", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := violation(tt.line) != ""; got != tt.want {
				t.Errorf("violation(%q) = %v, want %v", tt.line, got, tt.want)
			}
		})
	}
}

func TestRepositorySuppressions(t *testing.T) {
	repo := os.DirFS(filepath.Join("..", ".."))
	files, err := goSources(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		src, err := fs.ReadFile(repo, path)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if msg := violation(line); msg != "" {
				t.Errorf("%s:%d: %s", path, i+1, msg)
			}
		}
	}
}

// goSources lists the repository's Go files, minus vendored or scratch
// directories and this file, whose example lines are deliberate violations.
func goSources(repo fs.FS) ([]string, error) {
	skipDirs := map[string]bool{".git": true, ".tmp": true, "node_modules": true}
	var files []string
	err := fs.WalkDir(repo, ".", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && skipDirs[d.Name()]:
			return fs.SkipDir
		case d.IsDir(), !strings.HasSuffix(path, ".go"), path == "internal/lintpolicy/lintpolicy_test.go":
			return nil
		}
		files = append(files, path)
		return nil
	})
	return files, err
}
