package prereq

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"github.com/jpvelasco/ludus/internal/download"
)

// toolchainDownloadTimeout bounds one toolchain download: the archives are
// 1-1.6 GB, so this is generous, but a stalled transfer still ends.
const toolchainDownloadTimeout = 2 * time.Hour

// openToolchain reuses pinned cache bytes offline or obtains a verified
// replacement. The caller owns the verified handle until extraction or launch.
func openToolchain(path, url, pin string) (*os.File, error) {
	file, cacheErr := openPinnedToolchain(path, pin)
	if cacheErr == nil {
		fmt.Printf("Using verified cached toolchain: %s\n", path)
		return file, nil
	}
	fmt.Printf("Downloading toolchain from %s\n", url)
	ctx, cancel := context.WithTimeout(context.Background(), toolchainDownloadTimeout)
	defer cancel()
	if err := download.Verified(ctx, download.Request{URL: url, Dst: path, SHA256: pin, Progress: os.Stdout}); err != nil {
		return nil, fmt.Errorf("toolchain download (cache check: %v): %w", cacheErr, err)
	}
	return openPinnedToolchain(path, pin)
}

func openPinnedToolchain(path, pin string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("toolchain cache entry %s is not a regular file", path)
	}
	file, err := openToolchainReadOnly(path)
	if err != nil {
		return nil, err
	}
	// Read to EOF independently of the file offset retained for extraction.
	content := io.NewSectionReader(file, 0, math.MaxInt64)
	if err := download.VerifySHA256(content, pin); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
