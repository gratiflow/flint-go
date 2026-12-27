package mediaresizer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/storage"
)

func TestDeleteStorageKeys(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	disk, err := storage.New(config.Filesystems{
		Default: "local",
		Disks: map[string]config.Disk{
			"local": config.LocalDisk{Root: "files"},
		},
	}, dir, nil)
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}

	ctx := t.Context()
	if err := deleteStorageKeys(ctx, disk, nil); err != nil {
		t.Fatalf("empty keys: %v", err)
	}
	for _, key := range []string{"a/one.bin", "a/two.bin", "a/keep.bin"} {
		if err := disk.Put(ctx, key, []byte(key)); err != nil {
			t.Fatalf("put %s: %v", key, err)
		}
	}

	// Deletes multiple existing files and tolerates already-missing entries in the same batch.
	if err := deleteStorageKeys(ctx, disk, []string{"a/one.bin", "a/missing.bin", "a/two.bin"}); err != nil {
		t.Fatalf("deleteStorageKeys batch with missing entry: %v", err)
	}
	for _, removed := range []string{"a/one.bin", "a/two.bin"} {
		exists, err := disk.Exists(ctx, removed)
		if err != nil || exists {
			t.Fatalf("expected %s to be deleted, exists=%v err=%v", removed, exists, err)
		}
	}
	exists, err := disk.Exists(ctx, "a/keep.bin")
	if err != nil || !exists {
		t.Fatalf("expected a/keep.bin to remain, exists=%v err=%v", exists, err)
	}

	// Non-ErrNotExist failures (such as non-empty directories) must be surfaced with path context.
	for _, dirName := range []string{"nonempty-a", "nonempty-b"} {
		full := filepath.Join(dir, "files", "a", dirName)
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dirName, err)
		}
		if err := os.WriteFile(filepath.Join(full, "child.txt"), []byte("x"), 0o600); err != nil {
			t.Fatalf("write child %s: %v", dirName, err)
		}
	}
	if err := deleteStorageKeys(ctx, disk, []string{"a/nonempty-a", "a/nonempty-b"}); err == nil {
		t.Fatal("expected deleting non-empty directories to fail")
	} else {
		msg := err.Error()
		if !strings.Contains(msg, "a/nonempty-a") || !strings.Contains(msg, "a/nonempty-b") {
			t.Fatalf("expected joined error to include both failed paths, got %q", msg)
		}
	}
}
