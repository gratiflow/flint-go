package laravelmodel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gratiflow/flint-go/resource"
)

func orderRefs(first, last int) []resource.RevisionedID {
	out := make([]resource.RevisionedID, last-first+1)
	for i := range out {
		out[i] = resource.RevisionedID{ID: strconv.Itoa(first + i), Revision: "7"}
	}
	return out
}

func TestCollectionSelectionStorageThreshold(t *testing.T) {
	t.Parallel()
	ref := resource.RevisionedID{ID: strings.Repeat("x", 128), Revision: "1"}
	const size = 131
	var sum string
	for _, mode := range []SelectionStorageMode{"", MemoryOnly, MemoryThenTempFile} {
		for _, threshold := range []int64{size - 1, size, size + 1} {
			got := checkSelectionThreshold(t, mode, threshold, size, ref)
			if got != "" {
				if sum != "" && sum != got {
					t.Fatal("digest depends on storage")
				}
				sum = got
			}
		}
	}
}

func checkSelectionThreshold(t *testing.T, mode SelectionStorageMode, threshold, size int64, ref resource.RevisionedID) string {
	t.Helper()
	cfg := SelectionStorage{Mode: mode, MemoryBytes: threshold}
	if mode == MemoryThenTempFile {
		cfg.TempDir = t.TempDir()
	}
	w := newSelectionWriter(FilteredRows, cfg)
	if mode != MemoryThenTempFile {
		w.createTemp = func(string, string) (*os.File, error) {
			t.Fatal("attempted temporary file in memory-only mode")
			return nil, os.ErrPermission
		}
	}
	err := w.appendRef(ref)
	if threshold < size && mode != MemoryThenTempFile {
		if err == nil || w.data.file != nil || w.count != 0 {
			t.Fatalf("memory overflow: %v", err)
		}
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = w.finish(); err != nil {
		t.Fatal(err)
	}

	if (w.data.file != nil) != (threshold < size) {
		t.Fatalf("spill at %d", threshold)
	}
	if w.data.file != nil {
		info, err := w.data.file.Stat()
		if err != nil || info.Mode().Perm()&0o077 != 0 || info.Size() != size {
			t.Fatalf("private file: %v %v", info, err)
		}
	}
	for range 2 {
		err = w.ForEachBatch(t.Context(), 1, func(rows []resource.RevisionedID) error {
			if len(rows) != 1 || rows[0] != ref {
				t.Fatalf("read: %v", rows)
			}
			rows[0].Revision = ""
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	w.close()
	w.close()
	if cfg.TempDir != "" {
		files, err := os.ReadDir(cfg.TempDir)
		if err != nil || len(files) != 0 {
			t.Fatalf("remaining files: %v, %v", files, err)
		}
	}
	return w.digest()
}

func TestCollectionSelectionStorageLimits(t *testing.T) {
	t.Parallel()
	for _, cfg := range []SelectionStorage{
		{Mode: "other"},
		{MemoryBytes: -1},
		{MaxRows: -1},
		{MaxBytes: -1},
		{MemoryBytes: 2, MaxBytes: 1},
		{TempDir: "ignored"},
	} {
		if cfg.Validate() == nil {
			t.Fatalf("invalid config %+v", cfg)
		}
	}
	for _, cfg := range []SelectionStorage{
		{MaxRows: 1},
		{MaxBytes: 4},
		{Mode: MemoryThenTempFile, MemoryBytes: 1, MaxBytes: 4, TempDir: t.TempDir()},
	} {
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
		w := newSelectionWriter(FilteredRows, cfg)
		if err := w.finish(); err == nil {
			t.Fatal("empty selection")
		}
		if err := w.appendRef(resource.RevisionedID{ID: "1", Revision: "1"}); err != nil {
			t.Fatal(err)
		}
		if err := w.appendRef(resource.RevisionedID{ID: "2"}); err == nil || w.count != 1 {
			t.Fatal("limit ignored")
		}
		w.close()
	}
}

func TestCollectionSelectionStorageFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := SelectionStorage{Mode: MemoryThenTempFile, MemoryBytes: 1, TempDir: filepath.Join(dir, "missing")}
	w := newSelectionWriter(FilteredRows, cfg)
	if err := w.appendRef(resource.RevisionedID{ID: "1"}); err == nil {
		t.Fatal("unexpected fallback")
	}
	cfg.TempDir = dir
	w = newSelectionWriter(FilteredRows, cfg)
	if err := w.appendRef(resource.RevisionedID{ID: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := w.data.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.finish(); err == nil {
		t.Fatal("write error ignored")
	}
	w.close()
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("cleanup: %v %v", files, err)
	}
}

func TestCollectionSelectionStorageBatches(t *testing.T) {
	t.Parallel()
	w := newSelectionWriter(FilteredRows, SelectionStorage{Mode: MemoryThenTempFile, MemoryBytes: 4, TempDir: t.TempDir()})
	defer w.close()
	for _, ref := range orderRefs(1, 501) {
		if err := w.appendRef(ref); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.finish(); err != nil {
		t.Fatal(err)
	}
	for _, stop := range []error{context.Canceled, errors.New("stop")} {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		err := w.ForEachBatch(ctx, 500, func(rows []resource.RevisionedID) error {
			calls++
			if len(rows) != 500 || rows[0].ID != "1" || rows[499].ID != "500" {
				t.Fatal("bad batch")
			}
			if errors.Is(stop, context.Canceled) {
				cancel()
				return nil
			}
			return stop
		})
		cancel()
		if !errors.Is(err, stop) || calls != 1 {
			t.Fatalf("calls=%d, error %v", calls, err)
		}
	}
}

func BenchmarkCollectionSelectionStorage(b *testing.B) {
	for _, mode := range []SelectionStorageMode{MemoryOnly, MemoryThenTempFile} {
		b.Run(string(mode), func(b *testing.B) {
			cfg := SelectionStorage{Mode: mode}
			if mode == MemoryThenTempFile {
				cfg.MemoryBytes = 65536
				cfg.TempDir = b.TempDir()
			}
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					w := newSelectionWriter(FilteredRows, cfg)
					for i := 1; i <= 100000; i++ {
						if err := w.appendRef(resource.RevisionedID{ID: strconv.Itoa(i), Revision: "7"}); err != nil {
							b.Error(err)
							return
						}
					}
					if err := w.finish(); err != nil {
						b.Error(err)
						return
					}
					err := w.ForEachBatch(b.Context(), 500, func([]resource.RevisionedID) error { return nil })
					w.close()
					if err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}
