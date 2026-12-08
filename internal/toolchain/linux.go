package toolchain

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// LinuxHostArchDir is the host-architecture directory every Epic Linux
// toolchain contains; its bin/ holds the compiler UBT runs.
const LinuxHostArchDir = "x86_64-unknown-linux-gnu"

const linuxArchivePrefix = "native-linux-"

// DirName is the versioned directory UE expects under Linux_x64 (e.g.
// v26_clang-20.1.8-rockylinux8), taken from the Linux archive file name.
func (s *ToolchainSpec) DirName() string {
	name := strings.TrimPrefix(path.Base(s.LinuxArchiveURL), linuxArchivePrefix)
	return strings.TrimSuffix(name, ".tar.gz")
}

// LinuxSDKDir is where the engine keeps its bundled Linux-hosted toolchains:
// Engine/Extras/ThirdPartyNotUE/SDKs/HostLinux/Linux_x64.
func LinuxSDKDir(engineSourcePath string) string {
	return filepath.Join(engineSourcePath, "Engine", "Extras", "ThirdPartyNotUE", "SDKs", "HostLinux", "Linux_x64")
}

// VerifyLinuxToolchain reports why dir is not a usable Linux-hosted
// toolchain, or nil when its host compiler is an ELF executable. Matching the
// directory name is not enough: the Windows-hosted installer produces a
// directory of the same name that holds only .exe/.dll files (#858).
func VerifyLinuxToolchain(dir string) error {
	if IsWindowsHostedTree(dir) {
		return fmt.Errorf("%s holds Windows-hosted binaries (clang++.exe), not the Linux toolchain", dir)
	}
	compiler := filepath.Join(dir, LinuxHostArchDir, "bin", "clang++")
	f, err := os.Open(compiler)
	if err != nil {
		return fmt.Errorf("compiler %s not found", compiler)
	}
	defer f.Close()
	magic := make([]byte, 4)
	if _, err := io.ReadFull(f, magic); err != nil || !bytes.Equal(magic, []byte("\x7fELF")) {
		return fmt.Errorf("compiler %s is not an ELF executable", compiler)
	}
	return nil
}

// IsWindowsHostedTree reports whether dir has the signature of the Windows
// installer extracted into a Linux SDK directory: a clang++.exe and no ELF
// clang++ beside it.
func IsWindowsHostedTree(dir string) bool {
	bin := filepath.Join(dir, LinuxHostArchDir, "bin")
	if _, err := os.Stat(filepath.Join(bin, "clang++.exe")); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(bin, "clang++"))
	return err != nil
}
