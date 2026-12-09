package ci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jpvelasco/ludus/internal/runner"
	"github.com/jpvelasco/ludus/internal/testsupport"
)

// ciDryRunInstaller builds a RunnerInstaller whose runner is in dry-run mode
// (echoes commands, executes nothing) and captures echoed output. Mirrors the
// dryRunInstaller helper in runner_unix_test.go so these tests run on every OS.
func ciDryRunInstaller(t *testing.T) (*RunnerInstaller, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	return &RunnerInstaller{
		Runner:     &runner.Runner{DryRun: true, Stdout: &out, Stderr: &out},
		InstallDir: t.TempDir(),
		Labels:     "self-hosted,linux,x64",
		Name:       "test-runner",
		Repo:       "owner/repo",
	}, &out
}

// realRunner returns a non-dry-run runner that sends output to buffers, so
// tests that stub external tools on PATH execute those stubs hermetically.
func realRunner() *runner.Runner {
	return &runner.Runner{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
}

// writeArgFailingTool writes a PATH-injected stub named name that exits 1 when
// the argument at 1-based index argNum equals failValue; otherwise it prints
// stdout and exits 0.
func writeArgFailingTool(t *testing.T, name string, argNum int, failValue, stdout string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if runtime.GOOS == "windows" {
		script := "@echo off\n" +
			fmt.Sprintf("if \"%%%d\"==\"%s\" exit /b 1\n", argNum, failValue) +
			"echo " + stdout + "\n"
		if err := os.WriteFile(filepath.Join(dir, name+".bat"), []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	script := "#!/bin/sh\n" +
		fmt.Sprintf("[ \"$%d\" = \"%s\" ] && exit 1\n", argNum, failValue) +
		fmt.Sprintf("printf '%%s\\n' %q\n", stdout)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerInstallerInstallMetadata(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	token, version, err := ri.installMetadata(context.Background())
	if err != nil {
		t.Fatalf("installMetadata() error = %v", err)
	}
	if token == "" || version != "v2.338.2" {
		t.Errorf("installMetadata() = (%q, %q), want a token and pinned version v2.338.2", token, version)
	}
	if strings.Contains(output.String(), "releases/latest") {
		t.Errorf("default install queried latest runner release:\n%s", output.String())
	}
}

func TestRunnerInstallerInstallMetadataVersionOverride(t *testing.T) {
	tests := []struct {
		name             string
		requestedVersion string
		wantVersion      string
		wantLatestLookup bool
		allowUnpinned    bool
	}{
		{
			name:             "latest is explicit",
			requestedVersion: "latest",
			wantVersion:      defaultRunnerVersion,
			wantLatestLookup: true,
		},
		{
			name:             "pinned tag",
			requestedVersion: "2.338.1",
			wantVersion:      "v2.338.1",
			allowUnpinned:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ri, output := ciDryRunInstaller(t)
			ri.Version = tt.requestedVersion
			ri.AllowUnpinnedChecksum = tt.allowUnpinned
			_, version, err := ri.installMetadata(context.Background())
			if err != nil {
				t.Fatalf("installMetadata() error = %v", err)
			}
			if version != tt.wantVersion {
				t.Errorf("installMetadata() version = %q, want %q", version, tt.wantVersion)
			}
			gotLatestLookup := strings.Contains(output.String(), "repos/actions/runner/releases/latest")
			if gotLatestLookup != tt.wantLatestLookup {
				t.Errorf("latest release lookup = %t, want %t:\n%s", gotLatestLookup, tt.wantLatestLookup, output.String())
			}
		})
	}
}

func TestRunnerInstallerInstallMetadataTokenError(t *testing.T) {
	testsupport.FakeTool(t, "gh", testsupport.ToolBehavior{ExitCode: 1})
	ri := &RunnerInstaller{Runner: realRunner(), Repo: "owner/repo"}
	_, _, err := ri.installMetadata(context.Background())
	if err == nil || !strings.Contains(err.Error(), "getting registration token") {
		t.Fatalf("installMetadata() error = %v, want registration token error", err)
	}
}

func TestRunnerInstallerInstallMetadataVersionError(t *testing.T) {
	writeArgFailingTool(t, "gh", 2, "repos/actions/runner/releases/latest", "some-token")
	ri := &RunnerInstaller{Runner: realRunner(), Repo: "owner/repo", Version: "latest"}
	_, _, err := ri.installMetadata(context.Background())
	if err == nil || !strings.Contains(err.Error(), "getting runner version") {
		t.Fatalf("installMetadata() error = %v, want runner version error", err)
	}
}

func TestRunnerInstallerInstallMetadataRejectsUnpinnedBeforeToken(t *testing.T) {
	testsupport.FakeTool(t, "gh", testsupport.ToolBehavior{Stdout: "unused-token"})
	ri := &RunnerInstaller{Runner: realRunner(), Repo: "owner/repo", Version: "v2.338.1"}

	_, _, err := ri.installMetadata(context.Background())
	if err == nil || !strings.Contains(err.Error(), "--allow-unpinned-checksum") {
		t.Fatalf("installMetadata() error = %v, want unpinned-checksum guidance", err)
	}
}

func TestRunnerInstallerRegistrationToken(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	token, err := ri.registrationToken(context.Background())
	if err != nil {
		t.Fatalf("registrationToken() error = %v", err)
	}
	if token != "(dry-run)" {
		t.Errorf("registrationToken() = %q, want %q", token, "(dry-run)")
	}
	if !strings.Contains(output.String(), "gh api") {
		t.Errorf("dry-run output missing 'gh api':\n%s", output.String())
	}
}

func TestRunnerInstallerRegistrationTokenError(t *testing.T) {
	testsupport.FakeTool(t, "gh", testsupport.ToolBehavior{ExitCode: 1})
	ri := &RunnerInstaller{Runner: realRunner()}
	_, err := ri.registrationToken(context.Background())
	if err == nil || !strings.Contains(err.Error(), "getting registration token") {
		t.Fatalf("registrationToken() error = %v, want wrapped error", err)
	}
}

func TestRunnerInstallerLatestRunnerVersion(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	version, err := ri.latestRunnerVersion(context.Background())
	if err != nil {
		t.Fatalf("latestRunnerVersion() error = %v", err)
	}
	if version != "(dry-run)" {
		t.Errorf("latestRunnerVersion() = %q, want %q", version, "(dry-run)")
	}
	if !strings.Contains(output.String(), "gh api") {
		t.Errorf("dry-run output missing 'gh api':\n%s", output.String())
	}
}

func TestRunnerInstallerLatestRunnerVersionError(t *testing.T) {
	testsupport.FakeTool(t, "gh", testsupport.ToolBehavior{ExitCode: 1})
	ri := &RunnerInstaller{Runner: realRunner()}
	_, err := ri.latestRunnerVersion(context.Background())
	if err == nil || !strings.Contains(err.Error(), "getting runner version") {
		t.Fatalf("latestRunnerVersion() error = %v, want wrapped error", err)
	}
}

func TestRunnerInstallerDownloadRunner(t *testing.T) {
	tests := []struct {
		version string
		want    string
	}{
		{version: "v2.300.0", want: "actions-runner-linux-x64-2.300.0.tar.gz"},
		{version: "2.300.0", want: "actions-runner-linux-x64-2.300.0.tar.gz"},
	}
	for _, tt := range tests {
		ri, output := ciDryRunInstaller(t)
		got, err := ri.downloadRunner(context.Background(), ri.InstallDir, tt.version, defaultRunnerSHA256)
		if err != nil {
			t.Fatalf("downloadRunner(%q) error = %v", tt.version, err)
		}
		if got != tt.want {
			t.Errorf("downloadRunner(%q) = %q, want %q", tt.version, got, tt.want)
		}
		if !strings.Contains(output.String(), "+ download ") || !strings.Contains(output.String(), defaultRunnerSHA256) {
			t.Errorf("dry-run output missing the download line and its pinned SHA-256:\n%s", output.String())
		}
		versionTag := tt.version
		if !strings.HasPrefix(versionTag, "v") {
			versionTag = "v" + versionTag
		}
		wantURL := "https://github.com/actions/runner/releases/download/" + versionTag + "/" + tt.want
		if !strings.Contains(output.String(), wantURL) {
			t.Errorf("dry-run output missing URL %q:\n%s", wantURL, output.String())
		}
	}
}

func TestRunnerInstallerDownloadRunnerError(t *testing.T) {
	ri := &RunnerInstaller{Runner: realRunner(), releaseBaseURL: serveRunnerRelease(t, http.StatusInternalServerError, nil)}
	_, err := ri.downloadRunner(context.Background(), t.TempDir(), "v2.300.0", defaultRunnerSHA256)
	if err == nil || !strings.Contains(err.Error(), "downloading runner") {
		t.Fatalf("downloadRunner() error = %v, want wrapped error", err)
	}
}

func TestRunnerInstallerDownloadRunnerRefusesWithoutChecksum(t *testing.T) {
	dir := t.TempDir()
	ri := &RunnerInstaller{Runner: realRunner(), releaseBaseURL: serveRunnerRelease(t, http.StatusOK, []byte("archive"))}
	_, err := ri.downloadRunner(context.Background(), dir, "v2.300.0", "")
	if err == nil || !strings.Contains(err.Error(), "pin its SHA-256") {
		t.Fatalf("downloadRunner() error = %v, want a refusal that says to pin the SHA-256", err)
	}
	assertNoRunnerArchive(t, dir, "2.300.0")
}

func TestRunnerInstallerDownloadRunnerWritesVerifiedArchive(t *testing.T) {
	body := []byte("runner archive")
	dir := t.TempDir()
	ri := &RunnerInstaller{Runner: realRunner(), releaseBaseURL: serveRunnerRelease(t, http.StatusOK, body)}
	tarball, err := ri.downloadRunner(context.Background(), dir, "v2.300.0", sha256Hex(body))
	if err != nil {
		t.Fatalf("downloadRunner() error = %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, tarball)); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("archive content = %q, %v", got, err)
	}
}

// serveRunnerRelease stands in for the GitHub release download root.
func serveRunnerRelease(t *testing.T, status int, body []byte) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func assertNoRunnerArchive(t *testing.T, dir, version string) {
	t.Helper()
	for _, name := range []string{"actions-runner-linux-x64-" + version + ".tar.gz", "actions-runner-linux-x64-" + version + ".tar.gz.partial"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s should not exist (stat err = %v)", name, err)
		}
	}
}

func TestRunnerInstallerRunnerSHA256UsesPinnedDigest(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	got, err := ri.runnerSHA256(context.Background(), defaultRunnerVersion)
	if err != nil {
		t.Fatalf("runnerSHA256() error = %v", err)
	}
	if got != defaultRunnerSHA256 {
		t.Errorf("runnerSHA256() = %q, want pinned digest %q", got, defaultRunnerSHA256)
	}
	if strings.Contains(output.String(), "gh api") {
		t.Errorf("pinned checksum unexpectedly queried GitHub:\n%s", output.String())
	}
}

func TestRunnerInstallerRunnerSHA256RejectsUnpinnedVersion(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	_, err := ri.runnerSHA256(context.Background(), "v2.338.1")
	if err == nil || !strings.Contains(err.Error(), "--allow-unpinned-checksum") {
		t.Fatalf("runnerSHA256() error = %v, want unpinned-checksum guidance", err)
	}
	if strings.Contains(output.String(), "gh api") {
		t.Errorf("unpinned checksum queried GitHub without opt-in:\n%s", output.String())
	}
}

func TestRunnerInstallerRunnerSHA256AllowsUnpinnedVersionWithWarning(t *testing.T) {
	want := strings.Repeat("a", 64)
	testsupport.FakeTool(t, "gh", testsupport.ToolBehavior{Stdout: "sha256:" + want})
	stderr := &bytes.Buffer{}
	ri := &RunnerInstaller{
		Runner:                &runner.Runner{Stderr: stderr},
		AllowUnpinnedChecksum: true,
	}

	got, err := ri.runnerSHA256(context.Background(), "v2.338.1")
	if err != nil {
		t.Fatalf("runnerSHA256() error = %v", err)
	}
	if got != want {
		t.Errorf("runnerSHA256() = %q, want %q", got, want)
	}
	for _, wantWarning := range []string{"same source as the download", "does not independently authenticate"} {
		if !strings.Contains(stderr.String(), wantWarning) {
			t.Errorf("warning = %q, want it to contain %q", stderr.String(), wantWarning)
		}
	}
}

func TestRunnerInstallerRunnerSHA256UsesDefaultStderr(t *testing.T) {
	testsupport.FakeTool(t, "gh", testsupport.ToolBehavior{Stdout: "sha256:" + strings.Repeat("a", 64)})
	ri := &RunnerInstaller{Runner: realRunner(), AllowUnpinnedChecksum: true}
	ri.Runner.Stderr = nil

	if _, err := ri.runnerSHA256(context.Background(), "v2.338.1"); err != nil {
		t.Fatalf("runnerSHA256() error = %v", err)
	}
}

func TestRunnerInstallerRunnerSHA256Errors(t *testing.T) {
	tests := []struct {
		name     string
		behavior testsupport.ToolBehavior
		wantErr  string
	}{
		{
			name:     "release API failure",
			behavior: testsupport.ToolBehavior{ExitCode: 1},
			wantErr:  "getting runner SHA-256",
		},
		{
			name:     "invalid release digest",
			behavior: testsupport.ToolBehavior{Stdout: "not-a-sha256"},
			wantErr:  "no valid SHA-256 digest",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testsupport.FakeTool(t, "gh", tt.behavior)
			ri := &RunnerInstaller{Runner: realRunner(), AllowUnpinnedChecksum: true}

			_, err := ri.runnerSHA256(context.Background(), "v2.338.1")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("runnerSHA256() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestNormalizeRunnerVersionRejectsInvalid(t *testing.T) {
	if _, err := normalizeRunnerVersion("latest"); err == nil {
		t.Fatal("normalizeRunnerVersion(\"latest\") error = nil, want validation error")
	}
}

func TestRunnerInstallerExtractRunner(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	tarball := "actions-runner-linux-x64-2.300.0.tar.gz"
	if err := os.WriteFile(filepath.Join(ri.InstallDir, tarball), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ri.extractRunner(context.Background(), ri.InstallDir, tarball); err != nil {
		t.Fatalf("extractRunner() error = %v", err)
	}
	if !strings.Contains(output.String(), "tar xzf") {
		t.Errorf("dry-run output missing 'tar xzf':\n%s", output.String())
	}
	if _, err := os.Stat(filepath.Join(ri.InstallDir, tarball)); !os.IsNotExist(err) {
		t.Errorf("tarball still present after extractRunner(): %v", err)
	}
}

func TestRunnerInstallerExtractRunnerError(t *testing.T) {
	testsupport.FakeTool(t, "tar", testsupport.ToolBehavior{ExitCode: 1})
	ri := &RunnerInstaller{Runner: realRunner()}
	err := ri.extractRunner(context.Background(), t.TempDir(), "some.tar.gz")
	if err == nil || !strings.Contains(err.Error(), "extracting runner") {
		t.Fatalf("extractRunner() error = %v, want wrapped error", err)
	}
}

func TestRunnerInstallerConfigureRunner(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	if err := ri.configureRunner(context.Background(), ri.InstallDir, "tok-abc"); err != nil {
		t.Fatalf("configureRunner() error = %v", err)
	}
	out := output.String()
	for _, want := range []string{"config.sh", "--url https://github.com/owner/repo", "--token ********", "--unattended"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "tok-abc") {
		t.Errorf("dry-run output leaked the registration token:\n%s", out)
	}
}

func TestRunnerInstallerConfigureRunnerError(t *testing.T) {
	ri := &RunnerInstaller{Runner: realRunner()}
	err := ri.configureRunner(context.Background(), t.TempDir(), "tok-abc")
	if err == nil || !strings.Contains(err.Error(), "configuring runner") {
		t.Fatalf("configureRunner() error = %v, want wrapped error", err)
	}
}

func TestRunnerInstallerInstallRunnerFiles(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	if err := ri.installRunnerFiles(context.Background(), ri.InstallDir, "v2.338.2"); err != nil {
		t.Fatalf("installRunnerFiles() error = %v", err)
	}
	out := output.String()
	previous := -1
	for _, command := range []string{"+ download ", "tar xzf"} {
		index := strings.Index(out, command)
		if index < 0 || index <= previous {
			t.Errorf("dry-run output missing or out of order at %q:\n%s", command, out)
		}
		previous = index
	}
}

func TestRunnerInstallerInstallRunnerFilesMkdirError(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ri := &RunnerInstaller{Runner: realRunner()}
	err := ri.installRunnerFiles(context.Background(), filepath.Join(blocker, "sub"), "v2.300.0")
	if err == nil || !strings.Contains(err.Error(), "creating install directory") {
		t.Fatalf("installRunnerFiles() error = %v, want mkdir error", err)
	}
}

func TestRunnerInstallerInstallRunnerFilesDownloadError(t *testing.T) {
	ri := &RunnerInstaller{Runner: realRunner(), releaseBaseURL: serveRunnerRelease(t, http.StatusInternalServerError, nil)}
	err := ri.installRunnerFiles(context.Background(), t.TempDir(), "v2.338.2")
	if err == nil || !strings.Contains(err.Error(), "downloading runner") {
		t.Fatalf("installRunnerFiles() error = %v, want download error", err)
	}
}

func TestRunnerInstallerInstallRunnerFilesExtractError(t *testing.T) {
	testsupport.FakeTool(t, "tar", testsupport.ToolBehavior{ExitCode: 1})
	body := []byte("not really a tarball")
	pinRunnerVersionForTest(t, "v9.9.9", sha256Hex(body))
	ri := &RunnerInstaller{Runner: realRunner(), releaseBaseURL: serveRunnerRelease(t, http.StatusOK, body)}
	err := ri.installRunnerFiles(context.Background(), t.TempDir(), "v9.9.9")
	if err == nil || !strings.Contains(err.Error(), "extracting runner") {
		t.Fatalf("installRunnerFiles() error = %v, want extract error", err)
	}
}

// A tampered download must be rejected before extraction, leaving no archive.
func TestRunnerInstallerInstallRunnerFilesChecksumMismatchLeavesNoArchive(t *testing.T) {
	testsupport.FakeTool(t, "tar", testsupport.ToolBehavior{ExitCode: 1})
	dir := t.TempDir()
	ri := &RunnerInstaller{Runner: realRunner(), releaseBaseURL: serveRunnerRelease(t, http.StatusOK, []byte("tampered archive"))}

	err := ri.installRunnerFiles(context.Background(), dir, "v2.338.2")
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("installRunnerFiles() error = %v, want checksum mismatch error", err)
	}
	assertNoRunnerArchive(t, dir, "2.338.2")
}

// pinRunnerVersionForTest adds a temporary pinned digest and removes it afterwards.
func pinRunnerVersionForTest(t *testing.T, version, digest string) {
	t.Helper()
	runnerSHA256ByVersion[version] = digest
	t.Cleanup(func() { delete(runnerSHA256ByVersion, version) })
}

func TestRunnerInstallerFinishInstallNoService(t *testing.T) {
	ri, _ := ciDryRunInstaller(t)
	if err := ri.finishInstall(context.Background(), ri.InstallDir); err != nil {
		t.Fatalf("finishInstall() error = %v", err)
	}
}

func TestRunnerInstallerFinishInstallService(t *testing.T) {
	ri, output := ciDryRunInstaller(t)
	ri.Service = true
	if err := ri.finishInstall(context.Background(), ri.InstallDir); err != nil {
		t.Fatalf("finishInstall() error = %v", err)
	}
	out := output.String()
	for _, want := range []string{"svc.sh install", "svc.sh start"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out)
		}
	}
}

func TestRunnerInstallerFinishInstallServiceInstallError(t *testing.T) {
	testsupport.FakeTool(t, "sudo", testsupport.ToolBehavior{ExitCode: 1})
	ri := &RunnerInstaller{Runner: realRunner(), Service: true}
	err := ri.finishInstall(context.Background(), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "installing service") {
		t.Fatalf("finishInstall() error = %v, want installing-service error", err)
	}
}

func TestRunnerInstallerFinishInstallServiceStartError(t *testing.T) {
	writeArgFailingTool(t, "sudo", 2, "start", "")
	ri := &RunnerInstaller{Runner: realRunner(), Service: true}
	err := ri.finishInstall(context.Background(), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "starting service") {
		t.Fatalf("finishInstall() error = %v, want starting-service error", err)
	}
}
