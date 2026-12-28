package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func assertNoFiles(t *testing.T, dst string) {
	t.Helper()
	assertAbsent(t, dst)
	assertNoPartials(t, dst)
}

func assertNoPartials(t *testing.T, dst string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(dst), "*.partial"))
	if err != nil || len(matches) != 0 {
		t.Errorf("temporary files after download: %v, %v", matches, err)
	}
}

func assertAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			t.Errorf("%s should not exist after a failed download (stat err = %v)", p, err)
		}
	}
}

func TestVerifySHA256(t *testing.T) {
	const content = "fixture"
	pin := sum([]byte(content))
	for _, tt := range []struct {
		name string
		src  io.Reader
		pin  string
		want string
	}{
		{"valid pin", strings.NewReader(content), " " + strings.ToUpper(pin), ""},
		{"invalid pin", strings.NewReader(content), "invalid", "not 64 hex characters"},
		{"mismatch", strings.NewReader("other"), pin, "SHA-256 mismatch"},
		{"read failure", iotest.ErrReader(io.ErrUnexpectedEOF), pin, io.ErrUnexpectedEOF.Error()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := VerifySHA256(tt.src, tt.pin)
			if (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("VerifySHA256() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestVerifiedSuccess(t *testing.T) {
	payload := bytes.Repeat([]byte{0x42}, 4096)
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	})
	dst := filepath.Join(t.TempDir(), "tool.bin")
	var progress strings.Builder

	// Uppercase and padded digests are accepted: only the bytes matter.
	err := Verified(context.Background(), Request{URL: url, Dst: dst, SHA256: " " + strings.ToUpper(sum(payload)) + " ", Progress: &progress})
	if err != nil {
		t.Fatalf("Verified() error = %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("destination content wrong (err = %v)", err)
	}
	assertNoPartials(t, dst)
	if !strings.Contains(progress.String(), "100%") {
		t.Errorf("progress output = %q, want a 100%% line", progress.String())
	}
}

func TestVerifiedFailsClosedWithoutUsableChecksum(t *testing.T) {
	hits := 0
	url := serve(t, func(w http.ResponseWriter, r *http.Request) { hits++ })
	tests := []struct{ name, sha string }{
		{"missing", ""},
		{"blank", "   "},
		{"not hex", strings.Repeat("z", 64)},
		{"too short", "abcd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "x")
			err := Verified(context.Background(), Request{URL: url, Dst: dst, SHA256: tt.sha})
			if err == nil || !strings.Contains(err.Error(), "pin its SHA-256") {
				t.Fatalf("error = %v, want a refusal that says to pin the SHA-256", err)
			}
			assertNoFiles(t, dst)
		})
	}
	if hits != 0 {
		t.Errorf("server was contacted %d times; a download without a checksum must not start", hits)
	}
}

func TestVerifiedRejectsTamperedContent(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("tampered")) })
	dst := filepath.Join(t.TempDir(), "x")
	err := Verified(context.Background(), Request{URL: url, Dst: dst, SHA256: sum([]byte("expected"))})
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("error = %v, want SHA-256 mismatch", err)
	}
	assertNoFiles(t, dst)
}

func TestVerifiedFailureModes(t *testing.T) {
	good := sum([]byte("x"))
	tests := []struct {
		name    string
		handler http.HandlerFunc
		url     string
		dst     func(t *testing.T) string
		want    string
		// occupied means dst legitimately exists beforehand (only .partial must be absent).
		occupied bool
	}{
		{
			name:    "HTTP error",
			handler: func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) },
			want:    "403",
		},
		{
			name: "stream dies mid-transfer",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Length", "1000")
				_, _ = w.Write(bytes.Repeat([]byte{0x41}, 100))
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			},
			want: "downloading",
		},
		{
			name: "server unreachable",
			url: func() string {
				srv := httptest.NewServer(http.NotFoundHandler())
				srv.Close()
				return srv.URL
			}(),
			want: "downloading",
		},
		{
			name:    "destination is an existing directory",
			handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("x")) },
			dst: func(t *testing.T) string {
				dir := filepath.Join(t.TempDir(), "occupied")
				if err := os.MkdirAll(filepath.Join(dir, "child"), 0o755); err != nil {
					t.Fatal(err)
				}
				return dir
			},
			want:     "downloading",
			occupied: true,
		},
		{
			name: "malformed URL",
			url:  "://bad-url",
			want: "downloading",
		},
		{
			name:    "unwritable destination",
			handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("x")) },
			dst: func(t *testing.T) string {
				blocker := filepath.Join(t.TempDir(), "blocker")
				if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(blocker, "tool")
			},
			want: "downloading",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := tt.url
			if tt.handler != nil {
				url = serve(t, tt.handler)
			}
			dst := filepath.Join(t.TempDir(), "tool")
			if tt.dst != nil {
				dst = tt.dst(t)
			}
			err := Verified(context.Background(), Request{URL: url, Dst: dst, SHA256: good})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
			if tt.occupied {
				assertNoPartials(t, dst)
				return
			}
			assertNoFiles(t, dst)
		})
	}
}

func TestVerifiedHonorsContextCancellation(t *testing.T) {
	release := make(chan struct{})
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("12"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	dst := filepath.Join(t.TempDir(), "tool")
	if err := Verified(ctx, Request{URL: url, Dst: dst, SHA256: sum([]byte("x"))}); err == nil {
		t.Fatal("Verified() error = nil, want the context deadline to abort a stalled transfer")
	}
	assertNoFiles(t, dst)
}
