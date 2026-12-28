// Package download is the single way Ludus fetches a file from the network.
// Every download carries a required SHA-256 and fails closed without one, so
// a new call site cannot quietly skip verification.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Request describes one verified download.
type Request struct {
	// URL is the https source.
	URL string
	// Dst is the final path. Nothing is written there unless the checksum matches.
	Dst string
	// SHA256 is the expected lowercase hex digest. It is required.
	SHA256 string
	// Progress receives 10% progress lines; nil is silent.
	Progress io.Writer
}

var client = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	TLSHandshakeTimeout:   30 * time.Second,
	ResponseHeaderTimeout: 60 * time.Second,
}}

// Verified downloads req.URL to req.Dst and renames it into place only when
// the body hashes to req.SHA256. Each transfer owns its temporary file in the
// destination directory. Cancel ctx to abort the transfer.
func Verified(ctx context.Context, req Request) error {
	want, err := normalizeSHA256(req.SHA256)
	if err != nil {
		return fmt.Errorf("refusing to download %s: %w; pin its SHA-256 next to the URL before downloading", req.URL, err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", req.URL, err)
	}
	// #nosec G704 -- URLs come from pinned tables in this repository, never from user input.
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", req.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: HTTP %s", req.URL, resp.Status)
	}

	partial, err := os.CreateTemp(filepath.Dir(req.Dst), ".ludus-download-*.partial")
	if err != nil {
		return fmt.Errorf("downloading %s: %w", req.URL, err)
	}
	defer os.Remove(partial.Name())
	var dst io.Writer = partial
	if req.Progress != nil {
		dst = io.MultiWriter(partial, &progressWriter{out: req.Progress, total: resp.ContentLength})
	}
	copyErr := checkSHA256(io.TeeReader(resp.Body, dst), want)
	if err := errors.Join(copyErr, partial.Close(), ctx.Err()); err != nil {
		return fmt.Errorf("downloading %s: %w", req.URL, err)
	}
	if err := os.Rename(partial.Name(), req.Dst); err != nil {
		return fmt.Errorf("downloading %s: %w", req.URL, err)
	}
	return nil
}

// VerifySHA256 reads the entire stream and checks it against a required pin.
func VerifySHA256(src io.Reader, pin string) error {
	want, err := normalizeSHA256(pin)
	if err != nil {
		return err
	}
	return checkSHA256(src, want)
}

func checkSHA256(src io.Reader, want string) error {
	hash := sha256.New()
	if _, err := io.Copy(hash, src); err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("SHA-256 mismatch: got %s, want %s", got, want)
	}
	return nil
}

func normalizeSHA256(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", errors.New("no SHA-256 was supplied")
	}
	if raw, err := hex.DecodeString(s); err != nil || len(raw) != sha256.Size {
		return "", fmt.Errorf("SHA-256 %q is not 64 hex characters", s)
	}
	return s, nil
}

// progressWriter reports 10% steps as bytes pass through it.
type progressWriter struct {
	out         io.Writer
	total, done int64
	lastStep    int
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if p.total > 0 {
		if step := int(p.done * 10 / p.total); step > p.lastStep {
			p.lastStep = step
			fmt.Fprintf(p.out, "  Progress: %d%% (%d / %d MB)\n", step*10, p.done/(1<<20), p.total/(1<<20))
		}
	}
	return len(b), nil
}
