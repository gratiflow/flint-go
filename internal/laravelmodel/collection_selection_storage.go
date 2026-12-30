package laravelmodel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"runtime"

	"github.com/gratiflow/flint-go/resource"
)

// SelectionMode specifies which records a collection action receives.
type SelectionMode string

const (
	SelectedRows       SelectionMode = "selected"
	FilteredRows       SelectionMode = "filtered"
	AllAccessibleRows  SelectionMode = "allAccessible"
	selectionBatchSize               = 500
)

// SelectionStorageMode controls whether verified references may leave memory.
type SelectionStorageMode string

const (
	MemoryOnly         SelectionStorageMode = "memoryOnly"
	MemoryThenTempFile SelectionStorageMode = "memoryThenTempFile"
)

// SelectionStorage limits each request's verified references. Byte budgets
// count the route-safe ID, a tab, the decimal revision (if any) and a newline.
// Zero values select memory only, 4 MiB memory, 32 MiB total and 100,000 rows.
type SelectionStorage struct {
	Mode        SelectionStorageMode
	MemoryBytes int64
	MaxBytes    int64
	MaxRows     int
	TempDir     string
}

// Validate checks limits without touching the filesystem.
func (cfg SelectionStorage) Validate() error {
	switch cfg.Mode {
	case "", MemoryOnly:
		if cfg.TempDir != "" {
			return errors.New("selection TempDir requires MemoryThenTempFile")
		}
	case MemoryThenTempFile:
	default:
		return errors.New("unknown selection storage mode")
	}
	if cfg.MemoryBytes < 0 || cfg.MaxBytes < 0 || cfg.MaxRows < 0 {
		return errors.New("negative selection limit")
	}
	if cfg.MaxBytes > 0 && cfg.MemoryBytes > cfg.MaxBytes {
		return errors.New("selection MemoryBytes exceeds MaxBytes")
	}
	return nil
}

func (cfg SelectionStorage) defaults() SelectionStorage {
	if cfg.MaxRows == 0 {
		cfg.MaxRows = 100_000
	}
	if cfg.MaxBytes == 0 {
		cfg.MaxBytes = max(32<<20, cfg.MemoryBytes)
	}
	if cfg.MemoryBytes == 0 {
		cfg.MemoryBytes = min(4<<20, cfg.MaxBytes)
	}
	return cfg
}

// Selection is valid for one handler invocation. Batches can be read repeatedly.
type Selection struct {
	mode  SelectionMode
	count int
	sum   string
	data  *selectionData
}

type selectionData struct {
	memory   []byte
	file     *os.File
	size     int64
	closed   bool
	unlinked bool
}

// Mode reports how the operator selected the records.
func (s *Selection) Mode() SelectionMode { return s.mode }

// Count reports the number of verified references.
func (s *Selection) Count() int { return s.count }

func (s *Selection) digest() string { return s.sum }

func (s *Selection) close() {
	d := s.data
	if d == nil || d.closed {
		return
	}
	d.closed = true
	d.memory = nil
	if d.file != nil {
		_ = d.file.Close()
		if !d.unlinked {
			_ = os.Remove(d.file.Name())
		}
	}
}

// ForEachBatch reads private copies in stable order until cancellation or error.
func (s *Selection) ForEachBatch(ctx context.Context, size int, fn func([]resource.RevisionedID) error) error {
	if size <= 0 || fn == nil || s.data == nil || s.data.closed {
		return resource.ErrInvalidQuery
	}
	var src io.Reader = bytes.NewReader(s.data.memory)
	if s.data.file != nil {
		src = io.NewSectionReader(s.data.file, 0, s.data.size)
	}
	r := bufio.NewReader(src)
	for remaining := s.count; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch := make([]resource.RevisionedID, min(size, remaining))
		for i := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			line, err := r.ReadSlice('\n')
			if err != nil {
				return err
			}
			id, rev, ok := bytes.Cut(line[:len(line)-1], []byte{'\t'})
			if !ok {
				return io.ErrUnexpectedEOF
			}
			batch[i] = resource.RevisionedID{ID: string(id), Revision: string(rev)}
		}
		if err := fn(batch); err != nil {
			return err
		}
		remaining -= len(batch)
	}
	return ctx.Err()
}

type selectionWriter struct {
	*Selection
	cfg        SelectionStorage
	hash       hash.Hash
	out        *bufio.Writer
	createTemp func(string, string) (*os.File, error)
}

func newSelectionWriter(mode SelectionMode, cfg SelectionStorage) *selectionWriter {
	return &selectionWriter{
		Selection:  &Selection{mode: mode, data: &selectionData{}},
		cfg:        cfg.defaults(),
		hash:       sha256.New(),
		createTemp: os.CreateTemp,
	}
}

func selectionLimit() error {
	return &resource.ValidationError{Fields: map[string]string{formErrorKey: "Selection limit exceeded."}}
}

func (w *selectionWriter) appendRef(ref resource.RevisionedID) error {
	d := w.data
	n := int64(len(ref.ID) + len(ref.Revision) + 2)
	if w.count >= w.cfg.MaxRows || n > w.cfg.MaxBytes-d.size {
		return selectionLimit()
	}
	if w.out == nil && n > w.cfg.MemoryBytes-d.size {
		if w.cfg.Mode != MemoryThenTempFile {
			return selectionLimit()
		}
		if err := w.spill(); err != nil {
			return err
		}
	}
	line := []byte(ref.ID + "\t" + ref.Revision + "\n")
	if w.out != nil {
		if _, err := w.out.Write(line); err != nil {
			return err
		}
	} else {
		if cap(d.memory)-len(d.memory) < len(line) {
			capacity := min(w.cfg.MemoryBytes, max(4096, 2*d.size, d.size+n))
			tmp := make([]byte, len(d.memory), capacity)
			copy(tmp, d.memory)
			d.memory = tmp
		}
		d.memory = append(d.memory, line...)
	}
	_, _ = w.hash.Write(line)
	d.size += n
	w.count++
	return nil
}

func (w *selectionWriter) spill() error {
	f, err := w.createTemp(w.cfg.TempDir, "flint-selection-*")
	if err != nil {
		return err
	}
	w.data.file = f
	// Keep only the descriptor on Unix so cancellation or process termination
	// cannot leave a named file containing verified row identities.
	if runtime.GOOS != "windows" {
		if err = os.Remove(f.Name()); err != nil {
			return err
		}
		w.data.unlinked = true
	}
	w.out = bufio.NewWriter(f)
	if _, err = w.out.Write(w.data.memory); err != nil {
		return err
	}
	w.data.memory = nil
	return nil
}

func (w *selectionWriter) finish() error {
	if w.count == 0 {
		return &resource.ValidationError{Fields: map[string]string{formErrorKey: "No available records."}}
	}
	if w.out != nil {
		if err := w.out.Flush(); err != nil {
			return err
		}
	}
	w.sum = hex.EncodeToString(w.hash.Sum(nil))
	return nil
}
