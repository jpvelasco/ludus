//go:build !windows

package prereq

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
