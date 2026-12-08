package deploy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestREADMEDeployCommandsExist keeps the deployment matrix and build diagram
// in README.md honest: every `deploy <word>` they name must be a real
// subcommand (or an explicit flag form such as `deploy --target binary`).
func TestREADMEDeployCommandsExist(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("reading README.md: %v", err)
	}
	ref := regexp.MustCompile(`\bdeploy ([a-z][a-z-]*)\b`)
	checked := 0
	for i, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "|") && !strings.Contains(line, "-->") {
			continue
		}
		for _, m := range ref.FindAllStringSubmatch(line, -1) {
			checked++
			if sub, _, err := Cmd.Find([]string{m[1]}); err != nil || sub == Cmd {
				t.Errorf("README.md:%d documents `deploy %s`, which is not a deploy subcommand; use a real subcommand or `deploy --target %s`", i+1, m[1], m[1])
			}
		}
	}
	if checked == 0 {
		t.Fatal("found no `deploy <command>` references in README.md tables or diagrams; the pattern is stale")
	}
}
