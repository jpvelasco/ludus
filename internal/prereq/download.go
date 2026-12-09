package prereq

import (
	"context"
	"os"
	"time"

	"github.com/jpvelasco/ludus/internal/download"
)

// toolchainDownloadTimeout bounds one toolchain download: the archives are
// 1-1.6 GB, so this is generous, but a stalled transfer still ends.
const toolchainDownloadTimeout = 2 * time.Hour

// downloadFile fetches a toolchain file through the shared verified-download
// helper. sha256 is required; an empty one fails before any request is made.
func downloadFile(dst, url, sha256 string) error {
	ctx, cancel := context.WithTimeout(context.Background(), toolchainDownloadTimeout)
	defer cancel()
	return download.Verified(ctx, download.Request{URL: url, Dst: dst, SHA256: sha256, Progress: os.Stdout})
}
