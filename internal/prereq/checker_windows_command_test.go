//go:build windows

package prereq

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolchainPowerShellCommandPassesInstallerPathThroughEnvironment(t *testing.T) {
	installerPath := `C:\Users\a'b\Program Files\toolchain.exe`
	cmd := toolchainPowerShellCommand(installerPath,
		"Start-Process -FilePath $env:LUDUS_TOOLCHAIN_INSTALLER_PATH -Verb RunAs -Wait")
	if strings.Contains(cmd.Args[len(cmd.Args)-1], installerPath) {
		t.Fatalf("PowerShell script interpolates installer path: %s", cmd.Args[len(cmd.Args)-1])
	}
	for _, entry := range cmd.Env {
		if entry == "LUDUS_TOOLCHAIN_INSTALLER_PATH="+installerPath {
			return
		}
	}
	t.Fatalf("command environment does not preserve installer path %q", installerPath)
}

func TestToolchainReadHandleSharing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "installer.exe")
	moved := path + ".old"
	if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("while verifying or running", func(t *testing.T) {
		file, err := openToolchainReadOnly(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := os.ReadFile(path); err != nil {
			t.Fatalf("a second reader must be allowed: %v", err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err == nil {
			t.Error("a writer opened the held installer")
		}
		if err := os.Rename(path, moved); err == nil {
			t.Fatal("the held installer was renamed")
		}
	})
	if err := os.Rename(path, moved); err != nil {
		t.Fatalf("installer still locked after close: %v", err)
	}
}

func TestOpenToolchainReadOnlyRejectsInvalidPaths(t *testing.T) {
	for _, path := range []string{"bad\x00name", filepath.Join(t.TempDir(), "missing.exe")} {
		file, err := openToolchainReadOnly(path)
		if err == nil {
			_ = file.Close()
			t.Errorf("unexpected handle for invalid path %q", path)
		}
	}
}

func TestPinnedToolchainRejectsActiveWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "toolchain.exe")
	writer, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	// A valid pin for the empty file isolates the Windows sharing check.
	file, err := openPinnedToolchain(path, fmt.Sprintf("%x", sha256.Sum256(nil)))
	if err == nil {
		_ = file.Close()
		t.Fatal("opened an installer with an active writer")
	}
}
