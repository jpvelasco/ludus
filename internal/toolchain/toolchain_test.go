package toolchain

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func toolchain58Spec(t *testing.T) *ToolchainSpec {
	t.Helper()
	spec := LookupToolchain("5.8")
	if spec == nil {
		t.Fatal("no toolchain spec for 5.8")
	}
	return spec
}

func TestCheckToolchainLinux_FoundInEngineSDK(t *testing.T) {
	spec := toolchain58Spec(t)
	engineRoot := t.TempDir()
	sdkDir := filepath.Join(engineRoot, "Engine", "Extras", "ThirdPartyNotUE", "SDKs", "HostLinux", "Linux_x64")
	writeLinuxToolchain(t, filepath.Join(sdkDir, spec.DirPrefix+"-20.1.8-rockylinux8"))

	result := checkToolchainLinux(engineRoot, CheckResult{
		EngineVersion: "5.8",
		VersionSource: "config",
		Required:      spec,
	})
	if !result.Found {
		t.Errorf("checkToolchainLinux() Found = false, want true: %+v", result)
	}
	if !strings.Contains(result.Message, "found at") {
		t.Errorf("message %q missing 'found at'", result.Message)
	}
}

func TestCheckToolchainLinux_FoundViaMultiarchRoot(t *testing.T) {
	spec := toolchain58Spec(t)
	root := t.TempDir()
	toolDir := filepath.Join(root, spec.DirPrefix+"-20.1.8-rockylinux8")
	if err := os.MkdirAll(toolDir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LINUX_MULTIARCH_ROOT", root)

	result := checkToolchainLinux(t.TempDir(), CheckResult{
		EngineVersion: "5.8",
		VersionSource: "config",
		Required:      spec,
	})
	if !result.Found {
		t.Errorf("checkToolchainLinux() Found = false, want true via LINUX_MULTIARCH_ROOT: %+v", result)
	}
	if !strings.Contains(result.Message, "LINUX_MULTIARCH_ROOT") {
		t.Errorf("message %q missing LINUX_MULTIARCH_ROOT mention", result.Message)
	}
}

func TestCheckToolchainLinux_NotFound(t *testing.T) {
	spec := toolchain58Spec(t)
	t.Setenv("LINUX_MULTIARCH_ROOT", "")
	result := checkToolchainLinux(t.TempDir(), CheckResult{
		EngineVersion: "5.8",
		VersionSource: "config",
		Required:      spec,
	})
	if result.Found {
		t.Errorf("checkToolchainLinux() Found = true, want false: %+v", result)
	}
	if !strings.Contains(result.Message, "not found") {
		t.Errorf("message %q missing 'not found'", result.Message)
	}
}

// writeLinuxToolchain lays out the minimum a usable Linux-hosted toolchain
// holds: an ELF clang++ in the host architecture directory.
func writeLinuxToolchain(t *testing.T, dir string) {
	t.Helper()
	writeToolchainFile(t, filepath.Join(dir, LinuxHostArchDir, "bin", "clang++"), "\x7fELF\x02\x01\x01rest-of-binary")
}

func writeToolchainFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// writeWindowsToolchain reproduces #858: the Windows-hosted installer
// extracted into a Linux_x64 directory leaves .exe/.dll files and no ELF.
func writeWindowsToolchain(t *testing.T, dir string) {
	t.Helper()
	writeToolchainFile(t, filepath.Join(dir, LinuxHostArchDir, "bin", "clang++.exe"), "MZ-windows-binary")
	writeToolchainFile(t, filepath.Join(dir, "LTO.dll"), "MZ")
}

func TestVerifyLinuxToolchain(t *testing.T) {
	tests := []struct {
		name    string
		build   func(t *testing.T, dir string)
		wantErr string // empty means usable
	}{
		{"usable ELF compiler", writeLinuxToolchain, ""},
		{"windows-hosted tree", writeWindowsToolchain, "Windows-hosted"},
		{"compiler missing", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, LinuxHostArchDir), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "not found"},
		{"compiler is not an ELF", func(t *testing.T, dir string) {
			writeToolchainFile(t, filepath.Join(dir, LinuxHostArchDir, "bin", "clang++"), "#!/bin/sh\n")
		}, "not an ELF"},
		{"compiler is a directory", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, LinuxHostArchDir, "bin", "clang++"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "not an ELF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.build(t, dir)

			err := VerifyLinuxToolchain(dir)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("VerifyLinuxToolchain() = %v, want usable", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("VerifyLinuxToolchain() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestIsWindowsHostedTree(t *testing.T) {
	tests := []struct {
		name  string
		build func(t *testing.T, dir string)
		want  bool
	}{
		{"windows tree", writeWindowsToolchain, true},
		{"linux tree", writeLinuxToolchain, false},
		{"empty dir", func(*testing.T, string) {}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.build(t, dir)
			if got := IsWindowsHostedTree(dir); got != tt.want {
				t.Errorf("IsWindowsHostedTree() = %v, want %v", got, tt.want)
			}
		})
	}
}

// #858: the check used to accept any directory named like the toolchain, so
// the Windows-hosted tree reported OK and made Setup.sh skip the real one.
func TestCheckToolchainLinux_UnusableDirectory(t *testing.T) {
	spec := toolchain58Spec(t)
	t.Setenv("LINUX_MULTIARCH_ROOT", "")
	engineRoot := t.TempDir()
	toolDir := filepath.Join(LinuxSDKDir(engineRoot), spec.DirPrefix+"-20.1.8-rockylinux8")
	writeWindowsToolchain(t, toolDir)

	result := checkToolchainLinux(engineRoot, CheckResult{EngineVersion: "5.8", Required: spec})
	if result.Found {
		t.Fatalf("checkToolchainLinux() Found = true for a Windows-hosted tree: %+v", result)
	}
	for _, want := range []string{"not usable", toolDir, "ludus init --fix"} {
		if !strings.Contains(result.Message, want) {
			t.Errorf("message %q missing %q", result.Message, want)
		}
	}
}

func TestCheckToolchainLinux_UnusableDirectoryFallsBackToMultiarchRoot(t *testing.T) {
	spec := toolchain58Spec(t)
	engineRoot := t.TempDir()
	writeWindowsToolchain(t, filepath.Join(LinuxSDKDir(engineRoot), spec.DirPrefix+"-20.1.8-rockylinux8"))
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, spec.DirPrefix+"-20.1.8-rockylinux8"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LINUX_MULTIARCH_ROOT", root)

	result := checkToolchainLinux(engineRoot, CheckResult{EngineVersion: "5.8", Required: spec})
	if !result.Found || !strings.Contains(result.Message, "LINUX_MULTIARCH_ROOT") {
		t.Fatalf("checkToolchainLinux() = %+v, want found via LINUX_MULTIARCH_ROOT", result)
	}
}

// Every supported engine version must offer a Linux-hosted archive for the
// same toolchain its Windows installer ships, so #858 cannot regress per row.
func TestToolchainMap_LinuxArchiveMatchesInstaller(t *testing.T) {
	for version, spec := range toolchainMap {
		t.Run(version, func(t *testing.T) {
			installerDir := strings.TrimSuffix(path.Base(spec.InstallerURL), ".exe")
			if got := spec.DirName(); got != installerDir || !strings.HasPrefix(got, spec.DirPrefix) {
				t.Errorf("DirName() = %q, want %q (prefix %q)", got, installerDir, spec.DirPrefix)
			}
			want := "https://cdn.unrealengine.com/Toolchain_Linux/native-linux-" + installerDir + ".tar.gz"
			if spec.LinuxArchiveURL != want {
				t.Errorf("LinuxArchiveURL = %q, want %q", spec.LinuxArchiveURL, want)
			}
		})
	}
}

func TestLinuxSDKDir(t *testing.T) {
	got := LinuxSDKDir(filepath.Join("src", "UE"))
	want := filepath.Join("src", "UE", "Engine", "Extras", "ThirdPartyNotUE", "SDKs", "HostLinux", "Linux_x64")
	if got != want {
		t.Errorf("LinuxSDKDir() = %q, want %q", got, want)
	}
}

// Every downloadable toolchain file is pinned, so ludus init can never fetch
// an unverified archive or installer (#868).
func TestEveryToolchainDownloadIsPinned(t *testing.T) {
	hexDigest := regexp.MustCompile(`^[0-9a-f]{64}$`)
	specs := map[string]ToolchainSpec{"v26": v26Toolchain}
	for version, spec := range toolchainMap {
		specs[version] = spec
	}
	for version, spec := range specs {
		for _, f := range []struct{ kind, url, sha string }{
			{"installer", spec.InstallerURL, spec.InstallerSHA256},
			{"linux archive", spec.LinuxArchiveURL, spec.LinuxArchiveSHA256},
		} {
			if f.url != "" && !hexDigest.MatchString(f.sha) {
				t.Errorf("%s %s has URL %s but SHA-256 %q is not 64 lowercase hex characters", version, f.kind, f.url, f.sha)
			}
		}
	}
}
