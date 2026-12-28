package download

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Hold one transfer in its progress callback after bytes reach its staging file.
func pauseDownload(t *testing.T, req Request) func() {
	t.Helper()
	reader, writer := io.Pipe()
	req.Progress = writer
	done := make(chan error, 1)
	go func() {
		err := Verified(t.Context(), req)
		_ = writer.CloseWithError(err)
		done <- err
	}()
	finish := sync.OnceFunc(func() {
		_ = reader.Close()
		if err := <-done; err != nil {
			t.Errorf("paused transfer: %v", err)
		}
	})
	t.Cleanup(finish)
	if _, err := io.ReadFull(reader, make([]byte, 1)); err != nil {
		t.Fatalf("waiting for progress: %v", err)
	}
	return finish
}

func serveTransferFixture(w http.ResponseWriter, r *http.Request) {
	body := "first"
	if r.URL.Path == "/second" {
		body = "second"
	}
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	_, _ = io.WriteString(w, body)
}

func TestOverlappingDownloads(t *testing.T) {
	for _, tt := range []struct {
		name       string
		secondPin  string
		wantDuring string
	}{
		{"both succeed", sum([]byte("second")), "second"},
		{"one fails verification", sum([]byte("different")), "prior"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			url := serve(t, serveTransferFixture)
			dst := filepath.Join(t.TempDir(), "artifact")
			if err := os.WriteFile(dst, []byte("prior"), 0o600); err != nil {
				t.Fatal(err)
			}
			finish := pauseDownload(t, Request{URL: url + "/first", Dst: dst, SHA256: sum([]byte("first"))})
			err := Verified(t.Context(), Request{URL: url + "/second", Dst: dst, SHA256: tt.secondPin})
			if (err != nil) != (tt.wantDuring == "prior") {
				t.Fatalf("second download: %v", err)
			}
			assertFileDigest(t, dst, tt.wantDuring)
			finish()
			assertFileDigest(t, dst, "first")
			assertNoPartials(t, dst)
		})
	}
}

func assertFileDigest(t *testing.T, path, expected string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil || sum(body) != sum([]byte(expected)) {
		t.Fatalf("unexpected on-disk digest for %s: %v", path, err)
	}
}
