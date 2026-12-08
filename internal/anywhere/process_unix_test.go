//go:build !windows

package anywhere

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeScript writes an executable shell script and returns its path.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-wrapper.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("writing script: %v", err)
	}
	return path
}

func TestLaunchProcess_ImmediateExitReportsError(t *testing.T) {
	// A wrapper that exits immediately (e.g. bad config / missing binary) must
	// surface as an error rather than a false-positive "started".
	bin := writeScript(t, "exit 1")

	pid, err := launchProcess(bin, t.TempDir(), "/nonexistent/config.yaml")
	if err == nil {
		t.Fatalf("launchProcess: expected error for immediately-exiting wrapper, got nil (pid=%d)", pid)
	}
	if IsProcessAlive(pid) {
		t.Errorf("launchProcess: process %d still alive after immediate exit", pid)
	}
}

func TestLaunchProcess_StaysAliveSucceeds(t *testing.T) {
	// A wrapper that stays alive past the liveness window must be reported as
	// started, with a live PID. Sleep comfortably longer than launchLivenessWait.
	bin := writeScript(t, "sleep 30")

	pid, err := launchProcess(bin, t.TempDir(), "/some/config.yaml")
	if err != nil {
		t.Fatalf("launchProcess: unexpected error for long-lived wrapper: %v", err)
	}
	if pid <= 0 {
		t.Fatalf("launchProcess: expected positive pid, got %d", pid)
	}
	if !IsProcessAlive(pid) {
		t.Errorf("launchProcess: process %d should be alive", pid)
	}
	// Clean up the detached process.
	if err := StopServer(pid); err != nil {
		t.Logf("cleanup StopServer(%d): %v", pid, err)
	}
}

// An immediately-exiting wrapper's own error is the cause the user needs; the
// launch error quotes it so it is visible even after rollback (#860).
func TestLaunchProcess_ImmediateExitQuotesLogTail(t *testing.T) {
	bin := writeScript(t, `echo "failed to get shared config profile, default" >&2; exit 1`)
	workDir := t.TempDir()

	_, err := launchProcess(bin, workDir, "/nonexistent/config.yaml")

	if err == nil {
		t.Fatal("launchProcess: expected an error for an immediately-exiting wrapper")
	}
	for _, want := range []string{"server.log", "failed to get shared config profile, default"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestKillProcess(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid

	if err := killProcess(cmd.Process, pid); err != nil {
		t.Fatalf("killProcess() = %v, want the process killed", err)
	}
	_ = cmd.Wait()

	// A process that already exited is not an error: the goal is reached.
	if err := killProcess(cmd.Process, pid); err != nil {
		t.Errorf("killProcess() on an exited process = %v, want nil", err)
	}
}

func TestProcessAlreadyFinished(t *testing.T) {
	if !processAlreadyFinished(os.ErrProcessDone) {
		t.Error("processAlreadyFinished(os.ErrProcessDone) = false, want true")
	}
	if processAlreadyFinished(errors.New("operation not permitted")) {
		t.Error("processAlreadyFinished(other) = true, want false")
	}
}
