package prereq

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jpvelasco/ludus/internal/config"
	"github.com/jpvelasco/ludus/internal/dockerbuild"
	"github.com/jpvelasco/ludus/internal/toolchain"
)

// CheckResult represents the result of a single prerequisite check.
type CheckResult struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Warning bool   `json:"warning,omitempty"`
	Message string `json:"message"`
}

// Disk space requirements (GB). Native builds need room for a built engine
// (~280–320 GB). Container builds need far more: the multi-stage Docker build
// accumulates ~200 GB of BuildKit cache on top of the engine image, source, and
// artifacts (see README; 2 TB recommended, 1 TB minimum).
const (
	nativeDiskRequiredGB    = 300
	containerDiskRequiredGB = 1000
)

// diskCheckPath returns the filesystem path whose free space the disk-space
// check should measure. It uses the configured engine source path, but falls
// back to the current directory when that is unset OR when a prebuilt engine
// image is used — in the prebuilt case the host engine source tree is not
// required and may not exist, and statfs on a missing path fails spuriously.
func (c *Checker) diskCheckPath() string {
	if c.PrebuiltImage || c.EngineSourcePath == "" {
		return "."
	}
	return c.EngineSourcePath
}

// diskSpaceRequiredGB returns the free-disk requirement for the given backend.
// Container backends (docker/podman) require the larger container minimum.
func diskSpaceRequiredGB(backend string) int {
	if dockerbuild.IsContainerBackend(backend) {
		return containerDiskRequiredGB
	}
	return nativeDiskRequiredGB
}

// diskSpaceResult builds the Disk Space CheckResult from the measured free space
// and the configured backend. Platform files compute freeGB via the appropriate
// syscall and delegate here so the threshold logic is shared and testable.
func diskSpaceResult(freeGB uint64, backend string) CheckResult {
	requiredGB := diskSpaceRequiredGB(backend)
	if freeGB < uint64(requiredGB) {
		return CheckResult{
			Name:    "Disk Space",
			Passed:  false,
			Message: fmt.Sprintf("%d GB free, need %d GB", freeGB, requiredGB),
		}
	}
	return CheckResult{
		Name:    "Disk Space",
		Passed:  true,
		Message: fmt.Sprintf("%d GB free", freeGB),
	}
}

// Checker validates that all prerequisites for the Ludus pipeline are met.
type Checker struct {
	EngineSourcePath string
	EngineVersion    string
	Fix              bool
	GameConfig       *config.GameConfig
	// Backend is the configured container backend ("docker", "podman", or "").
	// When set, non-selected runtimes produce warnings instead of failures.
	Backend string
	// PrebuiltImage indicates a prebuilt engine container image is configured
	// (engine.dockerImage). A container game build against a prebuilt image does
	// not read the host engine source tree, so the Engine Source prerequisite is
	// not applicable and is skipped.
	PrebuiltImage bool
	// SkipAWS omits the AWS CLI and AWS credentials checks from RunAll, for
	// flows whose target never talks to AWS (e.g. a binary-export pipeline).
	SkipAWS bool
}

// NewChecker creates a new prerequisite checker.
func NewChecker(engineSourcePath, engineVersion string, fix bool, gameCfg *config.GameConfig) *Checker {
	return &Checker{
		EngineSourcePath: engineSourcePath,
		EngineVersion:    engineVersion,
		Fix:              fix,
		GameConfig:       gameCfg,
	}
}

// RunAll executes all prerequisite checks and returns the results.
func (c *Checker) RunAll() []CheckResult {
	var results []CheckResult

	results = append(results, c.checkOS())
	results = append(results, c.checkEngineSource())
	results = append(results, c.checkToolchain())
	results = append(results, c.checkGameContent())
	results = append(results, c.checkServerMap())
	results = append(results, c.checkDocker())
	results = append(results, c.checkPodman())
	results = append(results, c.checkWSL2())
	results = append(results, c.checkCrossArchEmulation())
	results = append(results, c.checkMacOSContainerBuild(runtime.GOOS))
	if !c.SkipAWS {
		results = append(results, c.checkCommand("aws", "AWS CLI"))
		results = append(results, c.checkAWSCredentials())
	}
	results = append(results, c.checkCommand("git", "Git"))
	results = append(results, c.checkCommand("go", "Go compiler"))
	results = append(results, c.checkGoVersion())
	results = append(results, c.checkMakeForWrapper(runtime.GOOS, runtime.GOARCH))
	results = append(results, c.platformChecks()...)
	results = append(results, c.checkDiskSpace())
	results = append(results, c.checkMemory())

	return results
}

// Validate runs a set of checks and returns an error if any fail.
// Warnings are printed but do not cause failure.
func Validate(results []CheckResult) error {
	failed := 0
	for _, res := range results {
		if !res.Passed {
			fmt.Printf("  [FAIL] %s: %s\n", res.Name, res.Message)
			failed++
		} else if res.Warning {
			fmt.Printf("  [WARN] %s: %s\n", res.Name, res.Message)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d prerequisite check(s) failed; run 'ludus init' for full diagnostics", failed)
	}
	return nil
}

// CheckEngineReady validates prerequisites for engine build commands.
func (c *Checker) CheckEngineReady() []CheckResult {
	return []CheckResult{c.checkEngineSource()}
}

// CheckGameReady validates prerequisites for game build commands. When a
// prebuilt engine image is configured (engine.dockerImage), the build runs
// inside that image and does not read the host engine source tree, so the
// Engine Source check is skipped — only game content is validated.
func (c *Checker) CheckGameReady() []CheckResult {
	if c.PrebuiltImage {
		return []CheckResult{c.checkGameContent()}
	}
	return []CheckResult{c.checkEngineSource(), c.checkGameContent()}
}

// CheckDockerReady validates prerequisites for container build commands
// (e.g. GameLift container fleet images). These are Docker-specific because
// GameLift container fleets require Docker-format images.
func (c *Checker) CheckDockerReady() []CheckResult {
	return []CheckResult{c.checkDocker(), c.checkCrossArchEmulation(), c.checkGoVersion()}
}

// CheckGameContainerReady validates that the container runtime is reachable
// before starting a container-backend game build.
func (c *Checker) CheckGameContainerReady() []CheckResult {
	return []CheckResult{c.checkContainerRuntime(), c.checkCrossArchEmulation()}
}

// checkContainerRuntime verifies that the configured container backend (docker
// or podman) is installed and its daemon/machine is running. Unlike
// checkDocker/checkPodman (which are advisory in RunAll), this returns a
// hard failure when the selected backend is unreachable.
func (c *Checker) checkContainerRuntime() CheckResult {
	switch c.Backend {
	case "podman":
		res := c.checkPodman()
		notReady := !res.Passed || (res.Warning && (strings.Contains(res.Message, "not running") || strings.Contains(res.Message, "not found")))
		if notReady {
			return CheckResult{
				Name:    "Container Runtime",
				Passed:  false,
				Message: fmt.Sprintf("podman backend selected but not ready: %s", res.Message),
			}
		}
		return CheckResult{Name: "Container Runtime", Passed: true, Message: res.Message}
	default: // docker
		res := c.checkDocker()
		if !res.Passed {
			return CheckResult{
				Name:    "Container Runtime",
				Passed:  false,
				Message: fmt.Sprintf("docker backend selected but not ready: %s — install Docker Desktop or start the docker service, then retry", res.Message),
			}
		}
		return CheckResult{Name: "Container Runtime", Passed: true, Message: res.Message}
	}
}

// CheckPushReady validates prerequisites for push commands (container/engine push).
func (c *Checker) CheckPushReady() []CheckResult {
	return []CheckResult{c.checkDocker(), c.checkAWSCredentials()}
}

// CheckAWSReady validates prerequisites for deploy and connect commands.
func (c *Checker) CheckAWSReady() []CheckResult {
	return []CheckResult{c.checkAWSCredentials()}
}

func (c *Checker) checkOS() CheckResult {
	switch runtime.GOOS {
	case "linux":
		return CheckResult{
			Name:    "Operating System",
			Passed:  true,
			Message: "Linux detected",
		}
	case "windows":
		return CheckResult{
			Name:    "Operating System",
			Passed:  true,
			Message: "Windows detected (client builds only; server pipeline requires Linux)",
		}
	case "darwin":
		return CheckResult{
			Name:    "Operating System",
			Passed:  true,
			Message: "macOS detected (container builds only; native server pipeline requires Linux)",
		}
	default:
		return CheckResult{
			Name:    "Operating System",
			Passed:  false,
			Message: fmt.Sprintf("unsupported OS: %s (need linux, windows, or darwin)", runtime.GOOS),
		}
	}
}

func (c *Checker) checkCommand(cmd, name string) CheckResult {
	_, err := exec.LookPath(cmd)
	if err != nil {
		return CheckResult{
			Name:    name,
			Passed:  false,
			Message: fmt.Sprintf("%s not found in PATH", cmd),
		}
	}
	return CheckResult{
		Name:    name,
		Passed:  true,
		Message: fmt.Sprintf("%s found", cmd),
	}
}

func (c *Checker) checkEngineSource() CheckResult {
	if c.PrebuiltImage {
		return CheckResult{
			Name:    "Engine Source",
			Passed:  true,
			Message: "skipped — using prebuilt engine image (engine.dockerImage)",
		}
	}

	if c.EngineSourcePath == "" {
		return CheckResult{
			Name:    "Engine Source",
			Passed:  false,
			Message: "engine sourcePath not configured",
		}
	}

	setupFile := "Setup.sh"
	if runtime.GOOS == "windows" {
		setupFile = "Setup.bat"
	}

	setupPath := filepath.Join(c.EngineSourcePath, setupFile)
	if _, err := os.Stat(setupPath); os.IsNotExist(err) {
		return CheckResult{
			Name:    "Engine Source",
			Passed:  false,
			Message: fmt.Sprintf("%s not found at %s", setupFile, setupPath),
		}
	}

	return CheckResult{
		Name:    "Engine Source",
		Passed:  true,
		Message: fmt.Sprintf("found at %s", c.EngineSourcePath),
	}
}

func (c *Checker) checkToolchain() CheckResult {
	if c.PrebuiltImage {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  true,
			Message: "skipped — using prebuilt engine image (engine.dockerImage)",
		}
	}

	if dockerbuild.IsContainerBackend(c.Backend) {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  true,
			Warning: true,
			Message: "skipped — not needed for " + c.Backend + " engine builds (Setup.sh fetches the toolchain inside the image)",
		}
	}

	if c.EngineSourcePath == "" {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  true,
			Warning: true,
			Message: "skipped (no engine source path)",
		}
	}

	tc := toolchain.CheckToolchain(c.EngineSourcePath, c.EngineVersion)

	// No known toolchain requirement (version undetected or no mapping)
	if tc.Required == nil {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  true,
			Warning: true,
			Message: tc.Message,
		}
	}

	// Toolchain found
	if tc.Found {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  true,
			Message: tc.Message,
		}
	}

	return c.toolchainNotFoundResult(tc)
}

// toolchainNotFoundResult builds the CheckResult for a known-but-missing
// toolchain. With --fix it downloads and installs the Epic cross-compile
// toolchain (Windows runs the NSIS installer; Unix/macOS extract Epic's
// Linux-hosted tar.gz). Without --fix, Windows warns and Unix/macOS fail hard
// so a missing Linux host toolchain is not silently skipped.
func (c *Checker) toolchainNotFoundResult(tc toolchain.CheckResult) CheckResult {
	if c.Fix {
		return c.fixCrossCompileToolchain(tc)
	}
	if runtime.GOOS == "windows" {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  true,
			Warning: true,
			Message: tc.Message + "; run with --fix to download and install",
		}
	}
	return CheckResult{
		Name:    "Toolchain",
		Passed:  false,
		Message: tc.Message + "; run with --fix to download and extract the toolchain",
	}
}

func (c *Checker) checkAWSCredentials() CheckResult {
	if _, err := exec.LookPath("aws"); err != nil {
		return CheckResult{Name: "AWS Credentials", Passed: true, Warning: true,
			Message: "skipped — AWS CLI not installed"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "aws", "sts", "get-caller-identity", "--output", "json")
	out, err := cmd.Output()
	if err != nil {
		return CheckResult{Name: "AWS Credentials", Passed: true, Warning: true,
			Message: "AWS credentials not configured or expired; run 'aws configure' or 'aws sso login'"}
	}
	var identity struct {
		Account string `json:"Account"`
		Arn     string `json:"Arn"`
	}
	if json.Unmarshal(out, &identity) != nil {
		return CheckResult{Name: "AWS Credentials", Passed: true, Warning: true,
			Message: "AWS CLI returned unexpected output"}
	}
	return CheckResult{Name: "AWS Credentials", Passed: true,
		Message: fmt.Sprintf("authenticated (account: %s)", identity.Account)}
}

func (c *Checker) checkServerMap() CheckResult {
	serverMap := ""
	if c.GameConfig != nil {
		serverMap = c.GameConfig.ServerMap
	}
	if serverMap == "" {
		return CheckResult{Name: "Server Map", Passed: true, Warning: true,
			Message: "skipped — no serverMap configured"}
	}

	contentDir := c.resolveContentDir()
	if contentDir == "" {
		return CheckResult{Name: "Server Map", Passed: true, Warning: true,
			Message: "skipped — could not determine project content directory"}
	}
	if _, err := os.Stat(contentDir); os.IsNotExist(err) {
		return CheckResult{Name: "Server Map", Passed: true, Warning: true,
			Message: "skipped — content directory does not exist yet"}
	}

	target := serverMap + ".umap"
	projectDir := filepath.Dir(contentDir) // e.g. .../Lyra

	// Search Content/ and Plugins/ — UE5 GameFeature plugins store maps
	// under Plugins/GameFeatures/<feature>/Content/Maps/.
	searchDirs := []string{contentDir, filepath.Join(projectDir, "Plugins")}

	for _, dir := range searchDirs {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}
		var foundPath string
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() && strings.EqualFold(d.Name(), target) {
				foundPath = path
				return filepath.SkipAll
			}
			return nil
		})
		if foundPath != "" {
			rel, _ := filepath.Rel(projectDir, foundPath)
			return CheckResult{Name: "Server Map", Passed: true,
				Message: fmt.Sprintf("'%s' found at %s", serverMap, rel)}
		}
	}

	return CheckResult{Name: "Server Map", Passed: true, Warning: true,
		Message: fmt.Sprintf("'%s.umap' not found under %s; verify serverMap in ludus.yaml", serverMap, projectDir)}
}

func (c *Checker) resolveContentDir() string {
	if c.GameConfig != nil && c.GameConfig.ProjectPath != "" {
		return filepath.Join(filepath.Dir(c.GameConfig.ProjectPath), "Content")
	}
	pn := "Lyra"
	if c.GameConfig != nil && c.GameConfig.ProjectName != "" {
		pn = c.GameConfig.ProjectName
	}
	if pn == "Lyra" && c.EngineSourcePath != "" {
		return filepath.Join(c.EngineSourcePath, "Samples", "Games", "Lyra", "Content")
	}
	return ""
}
