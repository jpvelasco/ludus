//go:build !windows

package prereq

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
)

// extractTarGz unpacks a gzip-compressed tar archive into dstDir, keeping the
// archive's file modes so compilers stay executable. Every write goes through
// an os.Root, so an entry name or symlink cannot place files outside dstDir.
func extractTarGz(archivePath, dstDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	root, err := os.OpenRoot(dstDir)
	if err != nil {
		return err
	}
	defer root.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := extractEntry(root, tr, hdr); err != nil {
			return fmt.Errorf("%s: %w", hdr.Name, err)
		}
	}
}

func extractEntry(root *os.Root, r io.Reader, hdr *tar.Header) error {
	name := path.Clean(hdr.Name)
	perm := hdr.FileInfo().Mode().Perm()
	switch hdr.Typeflag {
	case tar.TypeDir:
		return root.MkdirAll(name, perm|0o700)
	case tar.TypeReg:
		return extractFile(root, name, r, perm, hdr.Size)
	case tar.TypeSymlink:
		return extractSymlink(root, name, hdr.Linkname)
	case tar.TypeXGlobalHeader:
		return nil
	default:
		return fmt.Errorf("unsupported archive entry type %q", hdr.Typeflag)
	}
}

func extractFile(root *os.Root, name string, r io.Reader, perm os.FileMode, size int64) error {
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(f, r, size)
	return errors.Join(copyErr, f.Close())
}

// extractSymlink creates a link whose target stays inside the archive tree;
// Epic's toolchains only use relative links such as libc.so.6 -> libc-2.28.so.
func extractSymlink(root *os.Root, name, target string) error {
	if path.IsAbs(target) || !filepath.IsLocal(path.Join(path.Dir(name), target)) {
		return fmt.Errorf("symlink target %q leaves the archive", target)
	}
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	return root.Symlink(target, name)
}
