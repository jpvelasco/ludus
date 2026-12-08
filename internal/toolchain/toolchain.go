package toolchain

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// BuildVersion matches the Engine/Build/Build.version JSON structure.
type BuildVersion struct {
	MajorVersion int `json:"MajorVersion"`
	MinorVersion int `json:"MinorVersion"`
	PatchVersion int `json:"PatchVersion"`
}

// ToolchainSpec describes the required toolchain for an engine version.
type ToolchainSpec struct {
	SDKVersion   string // e.g. "v25"
	ClangMajor   int    // e.g. 18
	DirPrefix    string // e.g. "v25_clang-18" — used for directory matching
	InstallerURL string // Windows cross-compile toolchain installer URL
	// LinuxArchiveURL is the Linux-hosted toolchain Epic's SetupToolchain.sh
	// installs. InstallerURL holds Windows binaries and must never be
	// extracted into a Linux host's SDK tree (#858).
	LinuxArchiveURL string
	SignerIdentity  string // Expected Authenticode publisher for the Windows installer
}

// CheckResult holds the outcome of a toolchain check.
type CheckResult struct {
	EngineVersion string // e.g. "5.6"
	VersionSource string // "Build.version" or "config"
	Required      *ToolchainSpec
	Found         bool
	FoundPath     string
	Message       string
}

const epicGamesSignerIdentity = "Epic Games Inc."

// v26Toolchain is the Linux cross-compile toolchain shared by UE 5.7 and 5.8.
// Both releases pin the identical SDK (v26 / clang 20.1.8), verified against
// Engine/Config/Linux/Linux_SDK.json at the 5.7.3 and 5.8.0 release tags. Shared
// here so the URL/clang values can never drift between the two versions.
var v26Toolchain = ToolchainSpec{
	SDKVersion:     "v26",
	ClangMajor:     20,
	DirPrefix:      "v26_clang-20",
	InstallerURL:   "https://cdn.unrealengine.com/CrossToolchain_Linux/v26_clang-20.1.8-rockylinux8.exe",
	SignerIdentity: epicGamesSignerIdentity,

	LinuxArchiveURL: "https://cdn.unrealengine.com/Toolchain_Linux/native-linux-v26_clang-20.1.8-rockylinux8.tar.gz",
}

// toolchainMap maps engine major.minor versions to their required toolchain.
var toolchainMap = map[string]ToolchainSpec{
	"5.4": {SDKVersion: "v22", ClangMajor: 16, DirPrefix: "v22_clang-16", InstallerURL: "https://cdn.unrealengine.com/CrossToolchain_Linux/v22_clang-16.0.6-centos7.exe", LinuxArchiveURL: "https://cdn.unrealengine.com/Toolchain_Linux/native-linux-v22_clang-16.0.6-centos7.tar.gz", SignerIdentity: epicGamesSignerIdentity},
	"5.5": {SDKVersion: "v23", ClangMajor: 18, DirPrefix: "v23_clang-18", InstallerURL: "https://cdn.unrealengine.com/CrossToolchain_Linux/v23_clang-18.1.0-rockylinux8.exe", LinuxArchiveURL: "https://cdn.unrealengine.com/Toolchain_Linux/native-linux-v23_clang-18.1.0-rockylinux8.tar.gz", SignerIdentity: epicGamesSignerIdentity},
	"5.6": {SDKVersion: "v25", ClangMajor: 18, DirPrefix: "v25_clang-18", InstallerURL: "https://cdn.unrealengine.com/CrossToolchain_Linux/v25_clang-18.1.0-rockylinux8.exe", LinuxArchiveURL: "https://cdn.unrealengine.com/Toolchain_Linux/native-linux-v25_clang-18.1.0-rockylinux8.tar.gz", SignerIdentity: epicGamesSignerIdentity},
	"5.7": v26Toolchain,
	"5.8": v26Toolchain,
}

// ParseBuildVersion reads and parses the Build.version JSON file from the engine source.
func ParseBuildVersion(engineSourcePath string) (*BuildVersion, error) {
	path := filepath.Join(engineSourcePath, "Engine", "Build", "Build.version")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v BuildVersion
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("parsing Build.version: %w", err)
	}
	return &v, nil
}

// DetectEngineVersion tries to determine the engine major.minor version.
// It first reads Build.version from the engine source. If that fails, it
// falls back to the config string (e.g. "5.6.1" -> "5.6").
// Returns the version string and its source ("Build.version" or "config"),
// or empty strings if neither is available.
func DetectEngineVersion(engineSourcePath, configVersion string) (version, source string) {
	if engineSourcePath != "" {
		if bv, err := ParseBuildVersion(engineSourcePath); err == nil {
			return fmt.Sprintf("%d.%d", bv.MajorVersion, bv.MinorVersion), "Build.version"
		}
	}

	if configVersion != "" {
		parts := strings.SplitN(configVersion, ".", 3)
		if len(parts) >= 2 {
			return parts[0] + "." + parts[1], "config"
		}
	}

	return "", ""
}

// LookupToolchain returns the toolchain spec for a given engine major.minor
// version, or nil if the version has no known mapping.
func LookupToolchain(version string) *ToolchainSpec {
	if spec, ok := toolchainMap[version]; ok {
		return &spec
	}
	return nil
}

// CheckToolchain orchestrates engine version detection and platform-specific
// toolchain validation. It returns a CheckResult describing whether the
// required toolchain was found.
func CheckToolchain(engineSourcePath, configVersion string) CheckResult {
	if engineSourcePath == "" {
		return CheckResult{
			Message: "skipped (no engine source path)",
		}
	}

	version, source := DetectEngineVersion(engineSourcePath, configVersion)
	if version == "" {
		return CheckResult{
			Message: "could not detect engine version",
		}
	}

	spec := LookupToolchain(version)
	if spec == nil {
		return CheckResult{
			EngineVersion: version,
			VersionSource: source,
			Message:       fmt.Sprintf("engine %s has no known toolchain mapping", version),
		}
	}

	result := CheckResult{
		EngineVersion: version,
		VersionSource: source,
		Required:      spec,
	}

	if runtime.GOOS == "windows" {
		return checkToolchainWindows(engineSourcePath, result)
	}
	return checkToolchainLinux(engineSourcePath, result)
}

func checkToolchainLinux(engineSourcePath string, result CheckResult) CheckResult {
	spec := result.Required

	// Primary location: engine bundled SDK. A directory with the right name
	// is not enough (#858): Epic's SetupToolchain.sh skips installing when it
	// exists, so a Windows-hosted or partial tree would break every build.
	var unusable string
	if found, path := findToolchainDir(LinuxSDKDir(engineSourcePath), spec.DirPrefix); found {
		err := VerifyLinuxToolchain(path)
		if err == nil {
			result.Found = true
			result.FoundPath = path
			result.Message = fmt.Sprintf("toolchain %s found at %s (engine %s from %s)",
				spec.DirPrefix, path, result.EngineVersion, result.VersionSource)
			return result
		}
		unusable = fmt.Sprintf("toolchain %s at %s is not usable: %v; delete that directory and re-run 'ludus init --fix'",
			spec.DirPrefix, path, err)
	}

	// Fallback: LINUX_MULTIARCH_ROOT
	if multiarchRoot := os.Getenv("LINUX_MULTIARCH_ROOT"); multiarchRoot != "" {
		if found, path := findToolchainInRoot(multiarchRoot, spec.DirPrefix); found {
			result.Found = true
			result.FoundPath = path
			result.Message = fmt.Sprintf("toolchain %s found via LINUX_MULTIARCH_ROOT at %s (engine %s from %s)",
				spec.DirPrefix, path, result.EngineVersion, result.VersionSource)
			return result
		}
	}

	if unusable != "" {
		result.Message = unusable
		return result
	}
	result.Message = fmt.Sprintf("toolchain %s not found for engine %s; run Setup.sh or see Epic docs",
		spec.DirPrefix, result.EngineVersion)
	return result
}

func checkToolchainWindows(_ string, result CheckResult) CheckResult {
	spec := result.Required

	multiarchRoot := os.Getenv("LINUX_MULTIARCH_ROOT")
	if multiarchRoot == "" {
		result.Message = fmt.Sprintf("LINUX_MULTIARCH_ROOT not set (needed for Linux cross-compile, requires %s)",
			spec.DirPrefix)
		return result
	}

	if found, path := findToolchainInRoot(multiarchRoot, spec.DirPrefix); found {
		result.Found = true
		result.FoundPath = path
		result.Message = fmt.Sprintf("toolchain %s found via LINUX_MULTIARCH_ROOT (engine %s from %s)",
			spec.DirPrefix, result.EngineVersion, result.VersionSource)
		return result
	}

	result.Message = fmt.Sprintf("toolchain %s not found in LINUX_MULTIARCH_ROOT (%s) for engine %s",
		spec.DirPrefix, multiarchRoot, result.EngineVersion)
	return result
}

// findToolchainInRoot locates a toolchain directory matching prefix. It checks
// three locations to handle different LINUX_MULTIARCH_ROOT conventions:
//  1. rootDir contains a subdirectory matching prefix (user points to parent)
//  2. rootDir itself matches prefix (Epic's installer points to the toolchain)
//  3. rootDir's parent contains a sibling matching prefix (Epic's installer
//     points to a different version's toolchain)
func findToolchainInRoot(rootDir, prefix string) (bool, string) {
	// 1. Check subdirectories of rootDir
	if found, path := findToolchainDir(rootDir, prefix); found {
		return true, path
	}

	// 2. Check if rootDir itself matches the prefix
	cleanRoot := filepath.Clean(rootDir)
	if strings.HasPrefix(filepath.Base(cleanRoot), prefix) {
		return true, cleanRoot
	}

	// 3. Check sibling directories (parent of rootDir)
	parentDir := filepath.Dir(cleanRoot)
	if found, path := findToolchainDir(parentDir, prefix); found {
		return true, path
	}

	return false, ""
}

// findToolchainDir scans parentDir for a directory entry whose name starts
// with prefix (e.g. "v22_clang-18" matches "v22_clang-18.1.8-centos7").
// Returns whether a match was found and the full path.
func findToolchainDir(parentDir, prefix string) (bool, string) {
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		return false, ""
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			return true, filepath.Join(parentDir, e.Name())
		}
	}
	return false, ""
}

// LinuxToolchainPath returns the path to the Linux cross-compile toolchain
// for the given engine version and whether it was found. Checks the standard
// location: Engine/Extras/ThirdPartyNotUE/SDKs/HostLinux/Linux_x64/.
// version may carry a patch (e.g. "5.8.4"); it is normalized through
// DetectEngineVersion, the same way CheckToolchain does, so both agree.
// Returns ("", false) if the version is unknown or the toolchain is absent.
func LinuxToolchainPath(engineSourcePath, version string) (string, bool) {
	majorMinor, _ := DetectEngineVersion(engineSourcePath, version)
	spec := LookupToolchain(majorMinor)
	if spec == nil {
		return "", false
	}
	found, path := findToolchainDir(LinuxSDKDir(engineSourcePath), spec.DirPrefix)
	return path, found
}
