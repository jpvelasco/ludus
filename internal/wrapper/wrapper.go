package wrapper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/jpvelasco/ludus/internal/download"
	"github.com/jpvelasco/ludus/internal/powershell"
	"github.com/jpvelasco/ludus/internal/retry"
	"github.com/jpvelasco/ludus/internal/runner"
)

const (
	// WrapperRepo is the Git repository for the Amazon GameLift Game Server Wrapper.
	WrapperRepo = "https://github.com/amazon-gamelift/amazon-gamelift-servers-game-server-wrapper.git"
	// WrapperVersion is the Git tag to clone.
	WrapperVersion = "v1.1.0"
	// serverSDKURL is the pinned release URL for the GameLift Server SDK.
	serverSDKURL = "https://github.com/amazon-gamelift/amazon-gamelift-servers-go-server-sdk/releases/download/v5.4.0/GameLift-Go-ServerSDK-5.4.0.zip"
	// serverSDKSHA256 is the digest published for the server SDK release asset.
	serverSDKSHA256 = "2150eed69b668a671669b9707231386d2d5e53fe4fb1c6f47a73f7572eade4b5"
	// appPackage is the Go module path for ldflags version injection.
	appPackage = "github.com/amazon-gamelift/amazon-gamelift-servers-game-server-wrapper"
)

// CacheDir returns the cache directory for the game server wrapper.
func CacheDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("getting home directory: %w", err)
	}
	return filepath.Join(home, ".cache", "ludus", "game-server-wrapper"), nil
}

// BinaryPath returns the path to the cached wrapper binary for the given OS and architecture.
// targetOS should be "linux" or "windows"; arch should be "amd64" or "arm64".
func BinaryPath(cacheDir, targetOS, arch string) string {
	if targetOS == "" {
		targetOS = "linux"
	}
	if arch == "" {
		arch = "amd64"
	}
	name := "amazon-gamelift-servers-game-server-wrapper"
	if targetOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(cacheDir, "out", targetOS, arch,
		"gamelift-servers-managed-containers", name)
}

// EnsureBinary clones and builds the Amazon GameLift Game Server Wrapper,
// returning the path to the built binary. Results are cached in ~/.cache/ludus/.
// targetOS should be "linux" or "windows" (defaults to "linux").
// arch should be "amd64" or "arm64" (defaults to "amd64").
func EnsureBinary(ctx context.Context, r *runner.Runner, targetOS, arch string) (string, error) {
	if targetOS == "" {
		targetOS = "linux"
	}
	if arch == "" {
		arch = "amd64"
	}

	cacheDir, err := CacheDir()
	if err != nil {
		return "", err
	}

	binaryPath := BinaryPath(cacheDir, targetOS, arch)

	// Check if cached binary already exists
	if _, err := os.Stat(binaryPath); err == nil {
		fmt.Printf("  Using cached game server wrapper binary (%s/%s)\n", targetOS, arch)
		return binaryPath, nil
	}

	if err := ensureSource(ctx, r, cacheDir); err != nil {
		return "", err
	}

	// Build the wrapper
	fmt.Printf("  Building game server wrapper for %s/%s...\n", targetOS, arch)
	if err := buildWrapper(ctx, r, cacheDir, targetOS, arch); err != nil {
		return "", fmt.Errorf("building game server wrapper: %w", err)
	}

	// Verify the binary was produced
	if _, err := os.Stat(binaryPath); err != nil {
		return "", fmt.Errorf("wrapper binary not found after build at %s", binaryPath)
	}

	return binaryPath, nil
}

// ensureSource clones the game server wrapper repository if not already present.
func ensureSource(ctx context.Context, r *runner.Runner, cacheDir string) error {
	srcDir := filepath.Join(cacheDir, "src")
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		return nil
	}
	fmt.Println("  Cloning game server wrapper repository...")
	if err := os.MkdirAll(filepath.Dir(cacheDir), 0755); err != nil {
		return fmt.Errorf("creating cache directory: %w", err)
	}
	if err := retry.Do(ctx, retry.Default(), func() error {
		os.RemoveAll(cacheDir)
		return r.Run(ctx, "git", "clone", "--branch", WrapperVersion, "--depth", "1",
			WrapperRepo, cacheDir)
	}); err != nil {
		return fmt.Errorf("cloning game server wrapper: %w", err)
	}
	return nil
}

// UsesMake reports whether building the wrapper for the given target OS/arch
// shells out to `make` (the Makefile's native build target). This is the case
// only for a native linux/amd64 build on a Linux host; every other combination
// cross-compiles directly with `go build`. Prerequisite checks use this to
// decide whether `make` is a required host tool.
func UsesMake(targetOS, arch string) bool {
	return runtime.GOOS == "linux" && targetOS == "linux" && arch == "amd64"
}

// IsBinaryCached reports whether a prebuilt wrapper binary for the given target
// already exists in the cache. EnsureBinary returns early on a cache hit without
// building, so prerequisite checks use this to avoid requiring build tools
// (e.g. make) on hosts that already have a cached binary. A failure to resolve
// the cache directory is reported as not-cached (the build path, where the
// prerequisite genuinely applies).
func IsBinaryCached(targetOS, arch string) bool {
	cacheDir, err := CacheDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(BinaryPath(cacheDir, targetOS, arch))
	return err == nil
}

// buildWrapper builds the game server wrapper binary. On systems with make,
// it delegates to `make build` for native linux/amd64. Otherwise it runs
// the equivalent steps directly (cross-compilation or non-Linux targets).
func buildWrapper(ctx context.Context, r *runner.Runner, cacheDir, targetOS, arch string) error {
	if UsesMake(targetOS, arch) {
		return r.RunInDir(ctx, cacheDir, "make", "build")
	}
	return buildWrapperCross(ctx, r, cacheDir, targetOS, arch)
}

// buildWrapperCross replicates the Makefile's build target using curl and
// Go cross-compilation. Used for non-Linux-amd64 targets or Windows hosts.
func buildWrapperCross(ctx context.Context, r *runner.Runner, cacheDir, targetOS, arch string) error {
	if err := downloadWrapperSource(ctx, r, cacheDir); err != nil {
		return err
	}
	return buildWrapperBinary(ctx, r, cacheDir, targetOS, arch)
}

// downloadWrapperSource downloads and extracts the GameLift Server SDK
// into the cache directory if not already present.
func downloadWrapperSource(ctx context.Context, r *runner.Runner, cacheDir string) error {
	sdkZip := filepath.Join(cacheDir, "gamelift-servers-server-sdk.zip")
	sdkDir := filepath.Join(cacheDir, "src", "ext", "gamelift-servers-server-sdk")

	// Download the GameLift Server SDK if not already present
	if _, err := os.Stat(sdkZip); err != nil {
		fmt.Println("  Downloading GameLift Server SDK...")
		if err := downloadServerSDK(ctx, r, sdkZip); err != nil {
			return fmt.Errorf("downloading server SDK: %w", err)
		}
	}

	// Extract the SDK if not already present
	if _, err := os.Stat(sdkDir); err != nil {
		if err := verifyServerSDKChecksum(sdkZip, serverSDKSHA256); err != nil {
			return err
		}
		if err := os.MkdirAll(sdkDir, 0755); err != nil {
			return fmt.Errorf("creating SDK directory: %w", err)
		}
		if err := extractSDK(ctx, r, sdkZip, sdkDir); err != nil {
			return err
		}
	}

	return nil
}

// downloadServerSDK fetches the pinned server SDK through the verified-download
// helper, retrying transient failures. A dry run makes no request.
func downloadServerSDK(ctx context.Context, r *runner.Runner, sdkZip string) error {
	if r.DryRun {
		return nil
	}
	return fetchWithRetry(ctx, download.Request{URL: serverSDKURL, Dst: sdkZip, SHA256: serverSDKSHA256})
}

// fetchWithRetry downloads req, retrying transient failures.
func fetchWithRetry(ctx context.Context, req download.Request) error {
	return retry.Do(ctx, retry.Default(), func() error { return download.Verified(ctx, req) })
}

func verifyServerSDKChecksum(sdkZip, expected string) error {
	archive, err := os.Open(sdkZip)
	if err != nil {
		return fmt.Errorf("reading server SDK archive: %w", err)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, archive); err != nil {
		_ = archive.Close()
		return fmt.Errorf("checking server SDK checksum: %w", err)
	}
	if err := archive.Close(); err != nil {
		return fmt.Errorf("closing server SDK archive: %w", err)
	}

	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != expected {
		if err := os.Remove(sdkZip); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("server SDK checksum mismatch for %s; removing archive: %w", sdkZip, err)
		}
		return fmt.Errorf("server SDK checksum mismatch for %s", sdkZip)
	}
	return nil
}

// extractSDK extracts the SDK zip using the platform-appropriate tool.
func extractSDK(ctx context.Context, r *runner.Runner, sdkZip, sdkDir string) error {
	if runtime.GOOS == "windows" {
		if err := r.Run(ctx, "powershell", "-NoProfile", "-Command",
			sdkExtractPowerShellCommand(sdkZip, sdkDir)); err != nil {
			return fmt.Errorf("extracting server SDK: %w", err)
		}
		return nil
	}
	if err := r.Run(ctx, "unzip", "-o", sdkZip, "-d", sdkDir); err != nil {
		return fmt.Errorf("extracting server SDK: %w", err)
	}
	return nil
}

func sdkExtractPowerShellCommand(sdkZip, sdkDir string) string {
	return fmt.Sprintf("Expand-Archive -Path %s -DestinationPath %s -Force",
		powershell.QuoteSingleQuoted(sdkZip),
		powershell.QuoteSingleQuoted(sdkDir))
}

// buildWrapperBinary cross-compiles the wrapper for targetOS/arch and copies
// the config template into the output directory.
func buildWrapperBinary(ctx context.Context, r *runner.Runner, cacheDir, targetOS, arch string) error {
	srcDir := filepath.Join(cacheDir, "src")
	binaryPath := BinaryPath(cacheDir, targetOS, arch)
	binaryDir := filepath.Dir(binaryPath)
	if err := os.MkdirAll(binaryDir, 0755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}

	ldflags := fmt.Sprintf("-X '%s/internal.version=1.1.0'", appPackage)

	buildRunner := *r
	buildRunner.Env = append(slices.Clone(r.Env), "CGO_ENABLED=0", "GOOS="+targetOS, "GOARCH="+arch)
	if err := buildRunner.RunInDir(ctx, srcDir, "go", "build",
		"-trimpath", "-v",
		"-ldflags="+ldflags,
		"-o", binaryPath,
		"."); err != nil {
		return fmt.Errorf("go build: %w", err)
	}

	// Copy the managed-containers config template
	configSrc := filepath.Join(srcDir, "template", "template-managed-containers-config.yaml")
	configDst := filepath.Join(binaryDir, "config.yaml")
	configData, err := os.ReadFile(configSrc)
	if err != nil {
		return fmt.Errorf("reading config template: %w", err)
	}
	if err := os.WriteFile(configDst, configData, 0644); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	return nil
}
