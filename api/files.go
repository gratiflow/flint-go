package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"net/url"
	"slices"

	"go.laravel.com/config"
	"go.laravel.com/storage"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/resourcefiles"
	"github.com/gratiflow/flint-go/resource"
)

type fileModel interface {
	APIFileKey(ctx context.Context, id, key string) (string, error)
	PreflightAPIFile(ctx context.Context, id, key string, mutation resource.Mutation) error
}

func (e endpoint) validateFile() error {
	if _, ok := e.model.(fileModel); !ok {
		return resource.ErrForbidden
	}
	d := e.model.Definition()
	if !e.ext.readOnly() && (!d.Versioned || d.Snapshot) {
		return errors.New("requires a revision column")
	}
	for _, key := range e.ext.Fields {
		if !slices.ContainsFunc(d.Fields, func(f resource.Field) bool {
			if f.Key != key || f.Upload == nil {
				return false
			}
			switch e.ext.Kind {
			case FileDownload:
				return f.Read && !f.HideOnDetail
			case FileUpload:
				return f.Update && f.Upload.Mode == resource.Multipart && f.Upload.MaxBytes <= math.MaxInt64-panelweb.UploadFormOverhead
			case FileDelete:
				return f.Update && !f.Required
			default:
				return false
			}
		}) {
			return fmt.Errorf("invalid file field %q", key)
		}
	}
	return nil
}

// validateFileDisks runs when Laravel has resolved the host configuration.
// Detaching a reference never accesses storage. Ignore unpublished fields.
func (s *Server) validateFileDisks(cfg *config.Config) error {
	disks := cfg.Filesystems
	checked := make(map[string]bool)
	for _, route := range s.routes {
		if route.operation != FileDownload && route.operation != FileUpload {
			continue
		}
		for _, f := range route.model.Definition().Fields {
			if f.Upload == nil || !slices.Contains(route.ext.Fields, f.Key) {
				continue
			}
			name := f.Upload.Disk
			if name == "" {
				name = disks.Default
			}
			if !privateFileDisk(disks.Disks, name, checked) {
				return fmt.Errorf("api: %s.%s requires private file storage", route.publication.Name, f.Key)
			}
		}
	}
	return nil
}

func privateFileDisk(disks map[string]config.Disk, name string, checked map[string]bool) bool {
	if ok, seen := checked[name]; seen {
		return ok
	}
	switch disk := disks[name].(type) {
	case config.LocalDisk:
		return !disk.Public
	case config.S3Disk:
		return disk.URL == ""
	case config.CloudDisk:
		return disk.URL == ""
	case config.ReadThroughDisk:
		// A read can copy bytes onto the primary. Both disks must be
		// private, and a cycle must fail even before Laravel opens them.
		checked[name] = false
		checked[name] = privateFileDisk(disks, disk.Primary, checked) && privateFileDisk(disks, disk.Fallback, checked)
		return checked[name]
	default:
		return false
	}
}

func (e endpoint) fileField(raw string) (resource.Field, error) {
	q, err := url.ParseQuery(raw)
	key := q.Get("field")
	if err != nil || len(q) != 1 || len(q["field"]) != 1 || !identifier.Field.MatchString(key) {
		return resource.Field{}, resource.ErrInvalidQuery
	}
	if slices.Contains(e.ext.Fields, key) {
		for _, f := range e.model.Definition().Fields {
			if f.Key == key && f.Upload != nil {
				return f, nil
			}
		}
	}
	return resource.Field{}, resource.ErrForbidden
}

// Laravel parses multipart input before the handler. Narrow the host limits
// here and resolve the field again after applying the caller's live grants.
func (e endpoint) limitFileUpload(r *web.Request, next web.Next) *web.Response {
	limit := int64(1)
	if field, err := e.fileField(r.URL.RawQuery); err == nil {
		limit = field.Upload.MaxBytes
	}
	panelweb.LimitUpload(r, panelweb.UploadRoute(e.path, nil, limit))
	return next(r)
}

func fileDisk(ctx context.Context, settings *resource.Upload) *storage.Disk {
	disk := storage.From(ctx)
	if settings.Disk != "" {
		return disk.Disk(settings.Disk)
	}
	return disk
}

func (e endpoint) runFile(r *web.Request) (result, error) {
	field, err := e.fileField(r.URL.RawQuery)
	if err != nil {
		return result{}, err
	}
	files, ok := e.model.(fileModel)
	if !ok {
		return result{}, resource.ErrForbidden
	}
	ctx, id := r.Context(), r.PathValue("id")
	if e.ext.Kind != FileUpload && r.ContentLength != 0 {
		return result{}, resource.ErrInvalidQuery
	}
	if e.ext.Kind == FileDownload {
		key, err := files.APIFileKey(ctx, id, field.Key)
		if err != nil {
			return result{}, err
		}
		// A blank filename would expose the stored object's basename.
		return result{response: web.DiskDownload(fileDisk(ctx, field.Upload), key, field.Key)}, nil
	}
	revision, err := precondition(r, "")
	if err != nil || revision == "" {
		return result{}, resource.ErrInvalidQuery
	}
	change := resource.Mutation{Revision: revision}
	if e.ext.Kind == FileDelete {
		change.Values = map[string]json.RawMessage{field.Key: json.RawMessage("null")}
	} else {
		change.StoredFiles = map[string]string{field.Key: "pending"}
	}
	if err := files.PreflightAPIFile(ctx, id, field.Key, change); err != nil {
		return result{}, err
	}
	if e.ext.Kind == FileUpload {
		key, err := storeFile(r, field.Upload)
		if err != nil {
			return result{}, err
		}
		change.StoredFiles[field.Key] = key
	}
	row, err := e.model.Update(ctx, id, change)
	if err != nil {
		return result{}, err
	}
	return result{status: http.StatusOK, body: receipt{ID: row.ID, Revision: row.Revision}}, nil
}

func storeFile(r *web.Request, settings *resource.Upload) (string, error) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "multipart/form-data" || len(r.Header.Values("Content-Type")) != 1 {
		return "", resource.ErrInvalidQuery
	}
	var form map[string]any
	if err := r.BindInto(&form); err != nil || len(form) != 1 {
		return "", resource.ErrInvalidQuery
	}
	file, ok := form["file"].(*web.Upload)
	if !ok {
		return "", resource.ErrInvalidQuery
	}
	if err := resourcefiles.Validate(file, settings); err != nil {
		return "", &resource.ValidationError{}
	}
	return file.Store(r.Context(), fileDisk(r.Context(), settings), settings.Directory)
}
