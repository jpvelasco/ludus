//go:build !windows

package prereq

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jpvelasco/ludus/internal/toolchain"
)

const testToolchainDir = "v26_clang-20.1.8-rockylinux8"

// tarEntry is one archive member; typ defaults to a regular file.
type tarEntry struct {
	name string
	typ  byte
	mode int64
	body string
	link string
	pax  map[string]string // PAX records, for global header entries
}

// header fills in the defaults a tarEntry leaves out: regular file, mode 0755.
func (e tarEntry) header() *tar.Header {
	if e.typ == tar.TypeXGlobalHeader { // the writer accepts only PAX records here
		return &tar.Header{Typeflag: e.typ, PAXRecords: e.pax}
	}
	hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: e.mode, Linkname: e.link, PAXRecords: e.pax}
	if hdr.Typeflag == 0 {
		hdr.Typeflag = tar.TypeReg
	}
	if hdr.Mode == 0 {
		hdr.Mode = 0o755
	}
	if hdr.Typeflag == tar.TypeReg {
		hdr.Size = int64(len(e.body))
	}
	return hdr
}

func writeTarEntry(t *testing.T, tw *tar.Writer, e tarEntry) {
	t.Helper()
	hdr := e.header()
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(e.body)[:hdr.Size]); err != nil {
		t.Fatal(err)
	}
}

func buildArchive(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		writeTarEntry(t, tw, e)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// linuxToolchainEntries mirrors Epic's native-linux archive: an ELF host
// compiler plus a relative symlink, under an optional top-level folder.
func linuxToolchainEntries(prefix string) []tarEntry {
	archDir := prefix + toolchain.LinuxHostArchDir + "/"
	bin := archDir + "bin/"
	return []tarEntry{
		{name: "pax_global_header", typ: tar.TypeXGlobalHeader, pax: map[string]string{"comment": "built by test"}},
		{name: archDir, typ: tar.TypeDir},
		{name: bin, typ: tar.TypeDir},
		{name: bin + "clang++", body: "\x7fELF\x02\x01\x01compiler"},
		{name: bin + "clang", typ: tar.TypeSymlink, link: "clang++"},
		{name: prefix + "ToolchainVersion.txt", mode: 0o644, body: "v26"},
	}
}

func windowsToolchainEntries() []tarEntry {
	return []tarEntry{
		{name: toolchain.LinuxHostArchDir + "/bin/clang++.exe", body: "MZ"},
		{name: "LTO.dll", mode: 0o644, body: "MZ"},
	}
}

func serveBytes(t *testing.T, body []byte) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func archiveName() string { return "/native-linux-" + testToolchainDir + ".tar.gz" }

// isolateUserCache points the per-user cache at a temp dir so tests never
// touch (or trust) the developer's real cache.
func isolateUserCache(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	// Ask the OS where it puts the cache: XDG_CACHE_HOME on Linux, but
	// $HOME/Library/Caches on macOS, which ignores XDG_CACHE_HOME.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("os.UserCacheDir() error: %v", err)
	}
	return cache
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func testToolchainCheck(t *testing.T, archiveURL, archiveSHA256 string) toolchain.CheckResult {
	t.Helper()
	isolateUserCache(t)
	spec := &toolchain.ToolchainSpec{SDKVersion: uniqueSDKVersion(t), DirPrefix: "v26_clang-20", LinuxArchiveURL: archiveURL, LinuxArchiveSHA256: archiveSHA256}
	return toolchain.CheckResult{Required: spec}
}

// servedToolchainCheck serves a built archive and pins its real checksum.
func servedToolchainCheck(t *testing.T, entries []tarEntry) toolchain.CheckResult {
	t.Helper()
	body := buildArchive(t, entries)
	return testToolchainCheck(t, serveBytes(t, body)+archiveName(), sha256Hex(body))
}

func cachePathOf(t *testing.T, spec *toolchain.ToolchainSpec) string {
	t.Helper()
	path, err := cachedArchivePath(spec)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func installFrom(t *testing.T, root string, entries []tarEntry) (CheckResult, toolchain.CheckResult) {
	t.Helper()
	tc := servedToolchainCheck(t, entries)
	return installUnixCrossCompileToolchain(root, tc), tc
}

func TestInstallUnixCrossCompileToolchain_NoArchiveURL(t *testing.T) {
	got := installUnixCrossCompileToolchain(t.TempDir(), toolchain.CheckResult{})
	if !got.Passed || !got.Warning {
		t.Fatalf("got %+v, want pass+warning", got)
	}
}

func TestInstallUnixCrossCompileToolchain_NoEnginePath(t *testing.T) {
	got := installUnixCrossCompileToolchain("", toolchain.CheckResult{
		Required: &toolchain.ToolchainSpec{LinuxArchiveURL: "http://example.invalid" + archiveName(), DirPrefix: "v26_clang-20"},
	})
	if got.Passed || !strings.Contains(got.Message, "engine source path") {
		t.Fatalf("got %+v, want engine-path failure", got)
	}
}

func TestInstallUnixCrossCompileToolchain_DownloadFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)

	got := installUnixCrossCompileToolchain(t.TempDir(), testToolchainCheck(t, ts.URL+archiveName(), sha256Hex([]byte("x"))))
	if got.Passed || !strings.Contains(got.Message, "failed to download") {
		t.Fatalf("got %+v, want download failure", got)
	}
}

// A toolchain with no pinned checksum must never be downloaded, let alone
// extracted into the engine tree (#868).
func TestInstallUnixCrossCompileToolchain_RefusesWithoutChecksum(t *testing.T) {
	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits++ }))
	t.Cleanup(ts.Close)

	tc := testToolchainCheck(t, ts.URL+archiveName(), "")
	got := installUnixCrossCompileToolchain(t.TempDir(), tc)
	if got.Passed || !strings.Contains(got.Message, "pin its SHA-256") {
		t.Fatalf("got %+v, want a refusal that says to pin the SHA-256", got)
	}
	if hits != 0 {
		t.Errorf("server contacted %d times without a checksum", hits)
	}
}

func TestInstallUnixCrossCompileToolchain_RejectsChecksumMismatch(t *testing.T) {
	body := buildArchive(t, linuxToolchainEntries(testToolchainDir+"/"))
	tc := testToolchainCheck(t, serveBytes(t, body)+archiveName(), sha256Hex([]byte("a different archive")))
	root := t.TempDir()
	got := installUnixCrossCompileToolchain(root, tc)
	if got.Passed || !strings.Contains(got.Message, "SHA-256 mismatch") {
		t.Fatalf("got %+v, want checksum mismatch failure", got)
	}
	assertExists(t, cachePathOf(t, tc.Required), false)
	assertSDKDirEntries(t, root, nil)
}

// The native archive nests everything under a version folder; a flat layout
// is accepted too. Either way the result must be a usable Linux toolchain
// whose compiler kept its executable bit and whose symlink survived (#858).
func TestInstallUnixCrossCompileToolchain_ExtractsUsableToolchain(t *testing.T) {
	layouts := map[string]string{"nested": testToolchainDir + "/", "flat": ""}
	for name, prefix := range layouts {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			got, tc := installFrom(t, root, linuxToolchainEntries(prefix))
			if !got.Passed || !strings.Contains(got.Message, "extracted to") {
				t.Fatalf("got %+v, want successful extract", got)
			}
			target := filepath.Join(sdkDirFor(root), testToolchainDir)
			assertSDKDirEntries(t, root, []string{testToolchainDir})
			if err := toolchain.VerifyLinuxToolchain(target); err != nil {
				t.Errorf("extracted toolchain not usable: %v", err)
			}
			assertCompilerLayout(t, target)
			assertExists(t, cachePathOf(t, tc.Required), false)
		})
	}
}

func assertCompilerLayout(t *testing.T, target string) {
	t.Helper()
	bin := filepath.Join(target, toolchain.LinuxHostArchDir, "bin")
	info, err := os.Stat(filepath.Join(bin, "clang++"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("clang++ = %v, %v; want an executable file", info, err)
	}
	if dest, err := os.Readlink(filepath.Join(bin, "clang")); err != nil || dest != "clang++" {
		t.Errorf("clang symlink = %q, %v; want clang++", dest, err)
	}
}

func TestInstallUnixCrossCompileToolchain_ExtractFailures(t *testing.T) {
	tests := []struct {
		name    string
		entries []tarEntry
		raw     []byte
		want    string
	}{
		{"no compiler", []tarEntry{{name: "ToolchainVersion.txt", body: "v26"}}, nil, "not a usable Linux toolchain"},
		{"windows-hosted archive", windowsToolchainEntries(), nil, "Windows-hosted"},
		{"corrupt archive", nil, []byte("not-a-gzip-stream"), "failed to extract"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			body := tt.raw
			if body == nil {
				body = buildArchive(t, tt.entries)
			}
			tc := testToolchainCheck(t, serveBytes(t, body)+archiveName(), sha256Hex(body))

			got := installUnixCrossCompileToolchain(root, tc)
			if got.Passed || !strings.Contains(got.Message, tt.want) {
				t.Fatalf("got %+v, want failure containing %q", got, tt.want)
			}
			assertSDKDirEntries(t, root, nil)
			assertExists(t, cachePathOf(t, tc.Required), true)
		})
	}
}

func TestInstallUnixCrossCompileToolchain_UnexpectedArchiveName(t *testing.T) {
	body := buildArchive(t, linuxToolchainEntries(""))
	tc := testToolchainCheck(t, serveBytes(t, body)+"/native-linux-something-else.tar.gz", sha256Hex(body))

	got := installUnixCrossCompileToolchain(t.TempDir(), tc)
	if got.Passed || !strings.Contains(got.Message, "does not match") {
		t.Fatalf("got %+v, want archive-name failure", got)
	}
	assertExists(t, cachePathOf(t, tc.Required), false)
}

// Users who ran v0.12.0 have the Windows-hosted tree on disk; --fix must
// replace it instead of failing on the existing directory (#858).
func TestInstallUnixCrossCompileToolchain_ReplacesWindowsHostedTree(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(sdkDirFor(root), testToolchainDir)
	writeFiles(t, target, map[string]string{
		toolchain.LinuxHostArchDir + "/bin/clang++.exe": "MZ",
		"LTO.dll": "MZ",
	})

	got, _ := installFrom(t, root, linuxToolchainEntries(testToolchainDir+"/"))
	if !got.Passed {
		t.Fatalf("got %+v, want the Windows tree replaced", got)
	}
	if err := toolchain.VerifyLinuxToolchain(target); err != nil {
		t.Errorf("replacement toolchain not usable: %v", err)
	}
	assertExists(t, filepath.Join(target, "LTO.dll"), false)
}

func TestInstallUnixCrossCompileToolchain_LeavesUnrecognizedDirectoryAlone(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(sdkDirFor(root), testToolchainDir)
	writeFiles(t, target, map[string]string{"mine.txt": "keep"})

	got, tc := installFrom(t, root, linuxToolchainEntries(testToolchainDir+"/"))
	if got.Passed || !strings.Contains(got.Message, "already exists") {
		t.Fatalf("got %+v, want refusal to replace an unrecognized directory", got)
	}
	assertExists(t, filepath.Join(target, "mine.txt"), true)
	assertExists(t, cachePathOf(t, tc.Required), false) // refused before downloading
}

// The cached archive is extracted into the engine tree with executable bits,
// so it must live where no other local user can plant one (shared /tmp is not).
func TestCachedArchivePath_PrivatePerUserDirectory(t *testing.T) {
	cache := isolateUserCache(t)

	got, err := cachedArchivePath(&toolchain.ToolchainSpec{SDKVersion: "v26"})
	if err != nil {
		t.Fatalf("cachedArchivePath() error: %v", err)
	}
	if !strings.HasPrefix(got, cache) {
		t.Errorf("cachedArchivePath() = %q, want it under the user cache %q", got, cache)
	}
	info, err := os.Stat(filepath.Dir(got))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("cache dir mode = %v, %v; want 0700", info, err)
	}
}

func TestCachedArchivePath_RefusesSharedDirectory(t *testing.T) {
	shared := filepath.Join(isolateUserCache(t), "ludus", "toolchain")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(shared); err != nil || info.Mode().Perm()&0o077 == 0 {
		t.Skip("umask hides the group/other bits this test needs")
	}

	_, err := cachedArchivePath(&toolchain.ToolchainSpec{SDKVersion: "v26"})
	if err == nil || !strings.Contains(err.Error(), "accessible to other users") || !strings.Contains(err.Error(), "chmod 700") {
		t.Errorf("cachedArchivePath() error = %v, want a shared-directory refusal with the chmod hint", err)
	}
}

func TestCachedArchivePath_NoUserCacheDirectory(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")

	if _, err := cachedArchivePath(&toolchain.ToolchainSpec{SDKVersion: "v26"}); err == nil || !strings.Contains(err.Error(), "cache directory") {
		t.Errorf("cachedArchivePath() error = %v, want a cache-directory error", err)
	}
}

// A symlink planted at the cache path must be replaced by a real download,
// never followed or extracted.
func TestInstallUnixCrossCompileToolchain_IgnoresSymlinkedCacheEntry(t *testing.T) {
	root := t.TempDir()
	tc := servedToolchainCheck(t, linuxToolchainEntries(""))
	decoy := filepath.Join(t.TempDir(), "decoy.tar.gz")
	if err := os.WriteFile(decoy, []byte("decoy"), 0o600); err != nil {
		t.Fatal(err)
	}
	cached := cachePathOf(t, tc.Required)
	if err := os.Symlink(decoy, cached); err != nil {
		t.Fatal(err)
	}

	got := installUnixCrossCompileToolchain(root, tc)
	if !got.Passed {
		t.Fatalf("got %+v, want the planted link ignored and a fresh download used", got)
	}
	if data, err := os.ReadFile(decoy); err != nil || string(data) != "decoy" {
		t.Errorf("decoy = %q, %v; want it untouched", data, err)
	}
}

// A second init --fix run (or a retry after a failed extract) reuses the
// archive cached by the first instead of downloading 1.5 GB again.
func TestInstallUnixCrossCompileToolchain_ReusesCachedArchive(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "must not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)
	tc := testToolchainCheck(t, ts.URL+archiveName(), sha256Hex([]byte("x")))
	cached := cachePathOf(t, tc.Required)
	if err := os.WriteFile(cached, buildArchive(t, linuxToolchainEntries(testToolchainDir+"/")), 0o600); err != nil {
		t.Fatal(err)
	}

	got := installUnixCrossCompileToolchain(t.TempDir(), tc)
	if !got.Passed {
		t.Fatalf("got %+v, want the cached archive installed without a download", got)
	}
	assertExists(t, cached, false) // removed after a successful install
}

func TestInstallUnixCrossCompileToolchain_CannotCreateToolchainDirectory(t *testing.T) {
	tc := servedToolchainCheck(t, linuxToolchainEntries(""))
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := installUnixCrossCompileToolchain(notADir, tc)
	if got.Passed || !strings.Contains(got.Message, "failed to create toolchain directory") {
		t.Fatalf("got %+v, want a directory-creation failure", got)
	}
}

func TestInstallUnixCrossCompileToolchain_NoUserCacheDirectory(t *testing.T) {
	tc := servedToolchainCheck(t, linuxToolchainEntries(""))
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")

	got := installUnixCrossCompileToolchain(t.TempDir(), tc)
	if got.Passed || !strings.Contains(got.Message, "cache directory") {
		t.Fatalf("got %+v, want a cache-directory failure", got)
	}
}

func TestCachedArchivePath_CannotCreateDirectory(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A file where the cache root should be, on both Linux (XDG_CACHE_HOME)
	// and macOS ($HOME/Library/Caches).
	t.Setenv("HOME", blocker)
	t.Setenv("XDG_CACHE_HOME", blocker)

	if _, err := cachedArchivePath(&toolchain.ToolchainSpec{SDKVersion: "v26"}); err == nil {
		t.Error("cachedArchivePath() = nil error, want a failure when the cache dir cannot be created")
	}
}

func TestExtractTarGz_ReadErrors(t *testing.T) {
	junk := gzipBytes(t, bytes.Repeat([]byte{0x01}, 1024))
	tests := []struct {
		name    string
		archive func(dir string) string
		dst     func(dir string) string
	}{
		{"missing archive", func(dir string) string { return filepath.Join(dir, "none.tar.gz") }, func(dir string) string { return dir }},
		{"missing destination", func(dir string) string { return writeArchive(t, dir, buildArchive(t, linuxToolchainEntries(""))) }, func(dir string) string { return filepath.Join(dir, "none") }},
		{"gzip without tar content", func(dir string) string { return writeArchive(t, dir, junk) }, func(dir string) string { return dir }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := extractTarGz(tt.archive(dir), tt.dst(dir)); err == nil {
				t.Error("extractTarGz() = nil, want an error")
			}
		})
	}
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeArchive(t *testing.T, dir string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, "a.tar.gz")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractTarGz_RejectsUnsafeEntries(t *testing.T) {
	tests := []struct {
		name    string
		entries []tarEntry
		want    string
	}{
		{"parent traversal", []tarEntry{{name: "../escape.txt", body: "x"}}, "escape"},
		{"absolute path", []tarEntry{{name: "/tmp/escape.txt", body: "x"}}, "escape"},
		{"symlink out of tree", []tarEntry{{name: "link", typ: tar.TypeSymlink, link: "../../outside"}}, "leaves the archive"},
		{"absolute symlink", []tarEntry{{name: "link", typ: tar.TypeSymlink, link: "/etc"}}, "leaves the archive"},
		{"unsupported entry type", []tarEntry{{name: "pipe", typ: tar.TypeFifo}}, "unsupported archive entry type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			archive := filepath.Join(dir, "a.tar.gz")
			if err := os.WriteFile(archive, buildArchive(t, tt.entries), 0o600); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(dir, "dst")
			if err := os.Mkdir(dst, 0o755); err != nil {
				t.Fatal(err)
			}

			err := extractTarGz(archive, dst)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("extractTarGz() = %v, want error containing %q", err, tt.want)
			}
			assertExists(t, filepath.Join(dir, "escape.txt"), false)
		})
	}
}

// A link already on disk (as a hostile earlier entry could leave) must not
// redirect a later write outside the extraction directory: neither through a
// symlinked parent directory nor through a symlinked final path component.
func TestExtractTarGz_BlocksWriteThroughPlantedSymlink(t *testing.T) {
	tests := []struct {
		name  string
		plant func(dst, outside string) (link, target string) // returns link path and its target
		entry string
		leak  string // file that must not appear outside
	}{
		{"symlinked directory", func(dst, outside string) (string, string) {
			return filepath.Join(dst, "d"), outside
		}, "d/pwn.txt", "pwn.txt"},
		{"symlinked file", func(dst, outside string) (string, string) {
			return filepath.Join(dst, "f"), filepath.Join(outside, "victim.txt")
		}, "f", "victim.txt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			outside, dst := filepath.Join(dir, "outside"), filepath.Join(dir, "dst")
			for _, d := range []string{outside, dst} {
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			link, target := tt.plant(dst, outside)
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(dir, "a.tar.gz")
			if err := os.WriteFile(archive, buildArchive(t, []tarEntry{{name: tt.entry, body: "x"}}), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := extractTarGz(archive, dst); err == nil {
				t.Fatal("extractTarGz() = nil, want an error for a write through an escaping symlink")
			}
			assertExists(t, filepath.Join(outside, tt.leak), false)
		})
	}
}

func TestFindExtractedToolchain(t *testing.T) {
	dir := t.TempDir()
	if got := findExtractedToolchain(dir, "v26_clang-20"); got != "" {
		t.Fatalf("empty dir = %q, want empty", got)
	}
	if got := findExtractedToolchain(filepath.Join(dir, "missing"), "v26_clang-20"); got != "" {
		t.Fatalf("missing dir = %q, want empty", got)
	}
	want := filepath.Join(dir, testToolchainDir)
	if err := os.Mkdir(want, 0755); err != nil {
		t.Fatal(err)
	}
	if got := findExtractedToolchain(dir, "v26_clang-20"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func sdkDirFor(root string) string { return toolchain.LinuxSDKDir(root) }

func assertSDKDirEntries(t *testing.T, root string, want []string) {
	t.Helper()
	entries, err := os.ReadDir(sdkDirFor(root))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Linux_x64 entries = %v, want %v", got, want)
	}
}

func assertExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Lstat(path)
	if got := err == nil; got != want {
		t.Fatalf("exists(%s) = %v, want %v", path, got, want)
	}
}

func uniqueSDKVersion(t *testing.T) string {
	t.Helper()
	return "v26-test-" + strings.ReplaceAll(t.Name(), "/", "-") + "-" + filepath.Base(t.TempDir())
}
