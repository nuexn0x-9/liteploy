package storage

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ExportBackup writes a gzipped tar archive of all applications, users, and config to w.
// State and temp build directories are excluded to keep the backup lightweight.
func (s *Store) ExportBackup(w io.Writer) error {
	gw := gzip.NewWriter(w)
	defer gw.Close()

	tw := tar.NewWriter(gw)
	defer tw.Close()

	// Folders to include in backup
	includeDirs := []string{"applications", "users", "config"}

	for _, relDir := range includeDirs {
		absDir := filepath.Join(s.root, relDir)
		if _, err := os.Stat(absDir); os.IsNotExist(err) {
			continue
		}

		err := filepath.Walk(absDir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}

			// Exclude temporary build state / git repos to keep backup ultra small (< 100KB)
			if strings.Contains(path, filepath.Join("applications", "state")) ||
				strings.Contains(path, filepath.Join("applications", "repos")) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			relPath, err := filepath.Rel(s.root, path)
			if err != nil {
				return err
			}
			relPath = filepath.ToSlash(relPath)

			header, err := tar.FileInfoHeader(info, info.Name())
			if err != nil {
				return err
			}
			header.Name = relPath

			if err := tw.WriteHeader(header); err != nil {
				return err
			}

			if info.Mode().IsRegular() {
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				defer f.Close()
				if _, err := io.Copy(tw, f); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("export %s: %w", relDir, err)
		}
	}

	return nil
}

// maxBackupExtractedBytes caps total uncompressed bytes extracted from a backup archive
// to prevent gzip/tar decompression bombs on a 1 GB RAM VPS.
const maxBackupExtractedBytes = 256 << 20 // 256 MB

// ImportBackup extracts a gzipped tar backup archive safely into the storage root.
func (s *Store) ImportBackup(r io.Reader) error {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gr.Close()

	tr := tar.NewReader(io.LimitReader(gr, maxBackupExtractedBytes+1))
	var totalWritten int64

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}

		// Security: reject absolute paths, drive-letter paths, and traversal outside s.root.
		if filepath.IsAbs(header.Name) || filepath.VolumeName(header.Name) != "" {
			continue
		}
		cleanName := filepath.Clean(header.Name)
		if cleanName == "." || cleanName == "" || strings.HasPrefix(cleanName, "..") || strings.HasPrefix(cleanName, "/") || strings.HasPrefix(cleanName, "\\") {
			continue
		}

		targetPath, err := s.safePath(cleanName)
		if err != nil {
			continue
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0o750); err != nil {
				return fmt.Errorf("create dir %s: %w", cleanName, err)
			}
		case tar.TypeReg:
			remaining := maxBackupExtractedBytes - totalWritten
			if remaining < 0 || header.Size > remaining {
				return fmt.Errorf("backup archive exceeds maximum extracted size (%d MB)", maxBackupExtractedBytes>>20)
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o750); err != nil {
				return fmt.Errorf("create parent dir for %s: %w", cleanName, err)
			}
			perm := header.FileInfo().Mode().Perm() & 0o640
			if perm == 0 {
				perm = 0o640
			}
			outFile, err := os.OpenFile(targetPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, perm)
			if err != nil {
				return fmt.Errorf("create file %s: %w", cleanName, err)
			}
			n, err := io.Copy(outFile, io.LimitReader(tr, remaining+1))
			closeErr := outFile.Close()
			if err != nil {
				return fmt.Errorf("write file %s: %w", cleanName, err)
			}
			if closeErr != nil {
				return fmt.Errorf("close file %s: %w", cleanName, closeErr)
			}
			totalWritten += n
			if totalWritten > maxBackupExtractedBytes {
				return fmt.Errorf("backup archive exceeds maximum extracted size (%d MB)", maxBackupExtractedBytes>>20)
			}
		}
	}

	return nil
}
