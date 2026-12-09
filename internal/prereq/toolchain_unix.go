//go:build !windows

package prereq

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/jpvelasco/ludus/internal/toolchain"
)

// installUnixCrossCompileToolchain downloads Epic's Linux-hosted toolchain
// archive (the one SetupToolchain.sh installs) and extracts it into
// Engine/Extras/ThirdPartyNotUE/SDKs/HostLinux/Linux_x64/<version>. It must not
// use the Windows installer: that holds clang++.exe, which a Linux host cannot
// run, and its directory makes SetupToolchain.sh skip the real install (#858).
func installUnixCrossCompileToolchain(engineSourcePath string, tc toolchain.CheckResult) CheckResult {
	spec := tc.Required
	if spec == nil || spec.LinuxArchiveURL == "" {
		return CheckResult{Name: "Toolchain", Passed: true, Warning: true, Message: "no installer URL available for this engine version"}
	}
	if engineSourcePath == "" {
		return toolchainFailure("cannot install toolchain: engine source path is not set")
	}
	dirName := spec.DirName()
	if !strings.HasPrefix(dirName, spec.DirPrefix) {
		return toolchainFailure("archive %s does not match expected toolchain %s; extract it manually into Engine/Extras/ThirdPartyNotUE/SDKs/HostLinux/Linux_x64/<version>/", path.Base(spec.LinuxArchiveURL), spec.DirPrefix)
	}
	target := filepath.Join(toolchain.LinuxSDKDir(engineSourcePath), dirName)
	if err := clearWindowsHostedToolchain(target); err != nil {
		return toolchainFailure("%v", err)
	}
	archivePath, err := ensureToolchainArchive(spec)
	if err != nil {
		return toolchainFailure("failed to download toolchain archive: %v", err)
	}
	return extractUnixToolchain(target, spec, archivePath)
}

// clearWindowsHostedToolchain removes the directory an earlier ludus release
// left behind by extracting the Windows installer, so the real toolchain can
// take its place. Any other existing directory is left alone: it may hold
// something the user put there.
func clearWindowsHostedToolchain(target string) error {
	if _, err := os.Stat(target); err != nil {
		return nil
	}
	if !toolchain.IsWindowsHostedTree(target) {
		return fmt.Errorf("%s already exists and is not a Windows-hosted tree ludus can safely replace; move or delete it, then re-run 'ludus init --fix'", target)
	}
	fmt.Printf("Removing Windows-hosted toolchain left by an earlier ludus release: %s\n", target)
	return os.RemoveAll(target)
}

func toolchainFailure(format string, args ...any) CheckResult {
	return CheckResult{Name: "Toolchain", Passed: false, Message: fmt.Sprintf(format, args...)}
}

// cachedArchivePath is where the downloaded archive is kept: a private
// per-user directory, never the shared temp dir. The archive is extracted into
// the engine tree with executable bits, so a file another local user could
// plant at a predictable /tmp path would run as the compiler.
func cachedArchivePath(spec *toolchain.ToolchainSpec) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locating user cache directory: %w", err)
	}
	dir := filepath.Join(base, "ludus", "toolchain")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// MkdirAll leaves an existing directory's mode alone, so check it rather
	// than trust it: another user could plant an archive in a shared one.
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is accessible to other users; run 'chmod 700 %s' and retry", dir, dir)
	}
	return filepath.Join(dir, fmt.Sprintf("toolchain-%s.tar.gz", spec.SDKVersion)), nil
}

func ensureToolchainArchive(spec *toolchain.ToolchainSpec) (string, error) {
	archivePath, err := cachedArchivePath(spec)
	if err != nil {
		return "", err
	}
	// Reuse only a regular file; a link or anything else is replaced by the
	// download below (the rename swaps the entry, it never follows it).
	if info, err := os.Lstat(archivePath); err == nil && info.Mode().IsRegular() {
		fmt.Printf("Using cached toolchain archive: %s\n", archivePath)
		return archivePath, nil
	}
	fmt.Printf("Downloading Linux toolchain (%s)...\n", spec.DirPrefix)
	fmt.Printf("  URL: %s\n", spec.LinuxArchiveURL)
	fmt.Println("  This is a large download (about 1.5 GB), please be patient.")
	if err := downloadFile(archivePath, spec.LinuxArchiveURL, spec.LinuxArchiveSHA256); err != nil {
		return "", err
	}
	fmt.Printf("  Downloaded to %s\n", archivePath)
	return archivePath, nil
}

// extractUnixToolchain extracts the archive into a staging directory beside
// target and renames it into place, so a failed or unexpected extraction never
// leaves a partial tree in Linux_x64. The archive is removed after a
// successful install and kept otherwise so a retry can reuse it.
func extractUnixToolchain(target string, spec *toolchain.ToolchainSpec, archivePath string) CheckResult {
	sdkDir := filepath.Dir(target)
	if err := os.MkdirAll(sdkDir, 0755); err != nil {
		return toolchainFailure("failed to create toolchain directory: %v", err)
	}
	staging, err := os.MkdirTemp(sdkDir, ".ludus-extract-")
	if err != nil {
		return toolchainFailure("failed to create toolchain staging directory: %v", err)
	}
	defer os.RemoveAll(staging)

	fmt.Printf("Extracting toolchain into %s...\n", target)
	if err := extractTarGz(archivePath, staging); err != nil {
		return toolchainFailure("failed to extract toolchain archive: %v; delete %s and re-run 'ludus init --fix' to download it again", err, archivePath)
	}
	if err := promoteExtractedToolchain(staging, target, spec.DirPrefix); err != nil {
		return toolchainFailure("%v; delete %s and re-run 'ludus init --fix' to download it again", err, archivePath)
	}
	if err := os.Remove(archivePath); err == nil {
		fmt.Printf("  Removed archive %s\n", archivePath)
	}
	return CheckResult{Name: "Toolchain", Passed: true, Message: fmt.Sprintf("toolchain %s extracted to %s", spec.DirPrefix, target)}
}

// promoteExtractedToolchain moves the extracted toolchain root to target.
// Epic's archives are flat, but a top-level version folder is also accepted.
func promoteExtractedToolchain(staging, target, dirPrefix string) error {
	root := staging
	if nested := findExtractedToolchain(staging, dirPrefix); nested != "" {
		root = nested
	}
	if err := toolchain.VerifyLinuxToolchain(root); err != nil {
		return fmt.Errorf("extracted archive is not a usable Linux toolchain: %w", err)
	}
	if err := os.Rename(root, target); err != nil {
		return fmt.Errorf("failed to move extracted toolchain into place: %w", err)
	}
	return nil
}

func findExtractedToolchain(sdkDir, dirPrefix string) string {
	entries, err := os.ReadDir(sdkDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), dirPrefix) {
			return filepath.Join(sdkDir, e.Name())
		}
	}
	return ""
}
