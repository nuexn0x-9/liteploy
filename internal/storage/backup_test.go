package storage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestImportBackup_RejectsPathTraversal(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "data")
	store, err := New(root)
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)

	entries := []struct {
		name string
		data string
	}{
		{"../escaped.txt", "evil"},
		{"../../outside.txt", "evil"},
		{"config/valid.json", `{"ok":true}`},
	}
	for _, e := range entries {
		hdr := &tar.Header{
			Name: e.name,
			Mode: 0o644,
			Size: int64(len(e.data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("WriteHeader: %v", err)
		}
		if _, err := tw.Write([]byte(e.data)); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tw.Close: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gw.Close: %v", err)
	}

	if err := store.ImportBackup(&buf); err != nil {
		t.Fatalf("ImportBackup: %v", err)
	}

	if _, err := os.Stat(filepath.Join(parent, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal file escaped storage root")
	}
	if _, err := os.Stat(filepath.Join(root, "config", "valid.json")); err != nil {
		t.Fatalf("expected valid config file to be restored: %v", err)
	}
}
