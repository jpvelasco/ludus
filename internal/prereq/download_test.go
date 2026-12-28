package prereq

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestOpenToolchainCache(t *testing.T) {
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte("release")))
	for _, tt := range []struct {
		name, cached, pin, remote string
		wantRequests              int32
		wantOK                    bool
	}{
		{"valid offline", "release", pin, "", 0, true},
		{"corrupt cache replaced", "outdated", pin, "release", 1, true},
		{"replacement also mismatches", "outdated", pin, "incomplete", 1, false},
		{"missing pin", "release", "", "", 0, false},
		{"invalid pin", "release", "invalid", "", 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				_, _ = io.WriteString(w, tt.remote)
			}))
			defer server.Close()
			dst := filepath.Join(t.TempDir(), "toolchain")
			if err := os.WriteFile(dst, []byte(tt.cached), 0o600); err != nil {
				t.Fatal(err)
			}
			file, err := openToolchain(dst, server.URL, tt.pin)
			if file != nil {
				defer file.Close()
				assertToolchainContents(t, file)
			}
			if (err == nil) != tt.wantOK || (file != nil) != tt.wantOK || requests.Load() != tt.wantRequests {
				t.Fatalf("openToolchain: file returned=%t error=%v requests=%d", file != nil, err, requests.Load())
			}
		})
	}
}

func assertToolchainContents(t *testing.T, file *os.File) {
	t.Helper()
	got, err := io.ReadAll(file)
	if err != nil || string(got) != "release" {
		t.Fatalf("verified file not ready to read: %q, %v", got, err)
	}
}
