package testsupport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jpvelasco/ludus/internal/toolchain"
)

// TreeOption configures FakeEngineTree behavior.
type TreeOption func(*treeConfig)

// treeConfig holds the state for FakeEngineTree options.
type treeConfig struct {
	version        string
	linuxToolchain string
	skipSetup      bool
}

// WithVersion sets the Build.version contents (e.g. "5.7.4").
func WithVersion(v string) TreeOption {
	return func(tc *treeConfig) {
		tc.version = v
	}
}

// WithoutSetup omits Setup.bat and Setup.sh.
func WithoutSetup() TreeOption {
	return func(tc *treeConfig) {
		tc.skipSetup = true
	}
}

// WithLinuxToolchain creates a toolchain marker directory.
// v is the toolchain version string (e.g. "v26_clang-20.1.8-rockylinux8").
func WithLinuxToolchain(v string) TreeOption {
	return func(tc *treeConfig) {
		tc.linuxToolchain = v
	}
}

// FakeEngineTree creates a minimal UE5 engine source layout under t.TempDir()
// and returns its root. Sufficient to drive engine/game builders in dry-run.
func FakeEngineTree(t *testing.T, opts ...TreeOption) string {
	t.Helper()

	cfg := &treeConfig{version: "5.7.3"}
	for _, opt := range opts {
		opt(cfg)
	}

	root := t.TempDir()
	createTreeScripts(t, root, cfg)
	createTreeBuildVersion(t, root, cfg)
	createTreeToolchain(t, root, cfg)

	return root
}

// createTreeScripts creates Setup and GenerateProjectFiles scripts.
func createTreeScripts(t *testing.T, root string, cfg *treeConfig) {
	t.Helper()

	if !cfg.skipSetup {
		writeFile(t, filepath.Join(root, "Setup.bat"), "setup_bat")
		writeFile(t, filepath.Join(root, "Setup.sh"), "setup_sh")
	}

	writeFile(t, filepath.Join(root, "GenerateProjectFiles.bat"), "generate_bat")
	writeFile(t, filepath.Join(root, "GenerateProjectFiles.sh"), "generate_sh")

	batchDir := filepath.Join(root, "Engine", "Build", "BatchFiles")
	if err := os.MkdirAll(batchDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(batchDir, "Build.bat"), "build_bat")
	writeFile(t, filepath.Join(batchDir, "Build.sh"), "build_sh")
	writeFile(t, filepath.Join(batchDir, "RunUAT.bat"), "runuat_bat")
	writeFile(t, filepath.Join(batchDir, "RunUAT.sh"), "runuat_sh")
}

// createTreeBuildVersion creates the Build.version JSON file.
func createTreeBuildVersion(t *testing.T, root string, cfg *treeConfig) {
	t.Helper()

	buildVersionDir := filepath.Join(root, "Engine", "Build")
	versionParts := parseVersion(cfg.version)
	buildVersionData := map[string]int{
		"MajorVersion": versionParts.major,
		"MinorVersion": versionParts.minor,
		"PatchVersion": versionParts.patch,
	}
	versionJSON, err := json.Marshal(buildVersionData)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(buildVersionDir, "Build.version"), versionJSON, 0o644); err != nil {
		t.Fatal(err)
	}
}

// createTreeToolchain creates a usable Linux toolchain directory if requested:
// an ELF-headed clang++ stub, which is what toolchain.VerifyLinuxToolchain
// accepts (a bare directory is not a usable toolchain, #858).
func createTreeToolchain(t *testing.T, root string, cfg *treeConfig) {
	t.Helper()

	if cfg.linuxToolchain == "" {
		return
	}

	compilerDir := filepath.Join(toolchain.LinuxSDKDir(root), cfg.linuxToolchain, toolchain.LinuxHostArchDir, "bin")
	if err := os.MkdirAll(compilerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(compilerDir, "clang++"), []byte("\x7fELF-stub"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// writeFile is a test helper to write a file.
func writeFile(t *testing.T, path, kind string) {
	t.Helper()

	content := fileContent(kind)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fileContent returns stub file contents by kind.
func fileContent(kind string) string {
	stubs := map[string]string{
		"setup_bat":    "@echo off\nREM Setup batch file\n",
		"setup_sh":     "#!/bin/sh\n# Setup shell script\n",
		"generate_bat": "@echo off\nREM Generate project files\n",
		"generate_sh":  "#!/bin/sh\n# Generate project files\n",
		"build_bat":    "@echo off\nREM Build batch file\n",
		"build_sh":     "#!/bin/sh\n# Build shell script\n",
		"runuat_bat":   "@echo off\nREM RunUAT batch file\n",
		"runuat_sh":    "#!/bin/sh\n# RunUAT shell script\n",
	}
	if content, ok := stubs[kind]; ok {
		return content
	}
	return ""
}

// versionParts holds parsed version components.
type versionParts struct {
	major int
	minor int
	patch int
}

// parseVersion splits a version string like "5.7.3" into components. Missing or
// unparsable segments keep their default, so "5.8" yields major 5, minor 8,
// patch 3.
func parseVersion(v string) versionParts {
	parts := versionParts{major: 5, minor: 7, patch: 3}
	if v == "" {
		return parts
	}

	targets := []*int{&parts.major, &parts.minor, &parts.patch}
	for i, seg := range strings.Split(v, ".") {
		if i >= len(targets) {
			break
		}
		if n, err := strconv.Atoi(seg); err == nil {
			*targets[i] = n
		}
	}

	return parts
}

// FakeProject creates a .uproject file + Content/ directory and returns the .uproject path.
func FakeProject(t *testing.T, name string) string {
	t.Helper()

	root := t.TempDir()
	uprojectPath := filepath.Join(root, name+".uproject")

	// Create minimal .uproject JSON
	uprojectData := map[string]any{
		"FileVersion":       3,
		"EngineAssociation": "5.7",
		"Category":          "Games",
		"Description":       "Test project",
		"Modules":           []any{},
		"TargetPlatforms":   []any{"Linux"},
	}

	uprojectJSON, err := json.Marshal(uprojectData)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(uprojectPath, uprojectJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	// Create Content/ directory
	contentDir := filepath.Join(root, "Content")
	if err := os.MkdirAll(contentDir, 0o755); err != nil {
		t.Fatal(err)
	}

	return uprojectPath
}
