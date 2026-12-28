package api

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/resource"
)

// Additional operations are opt-in. A keyed endpoint gets its own operation,
// for example Action on key "approve" becomes "action.approve".
const (
	RelationList    Operation = "relation-list"
	RelationCreate  Operation = "relation-create"
	RelationUpdate  Operation = "relation-update"
	RelationAttach  Operation = "relation-attach"
	RelationDetach  Operation = "relation-detach"
	Action          Operation = "action"
	BulkAction      Operation = "bulk-action"
	BulkUpdate      Operation = "bulk-update"
	BulkDelete      Operation = "bulk-delete"
	Trash           Operation = "trash"
	Restore         Operation = "restore"
	ForceDelete     Operation = "force-delete"
	BulkRestore     Operation = "bulk-restore"
	BulkForceDelete Operation = "bulk-force-delete"
	History         Operation = "history"
	Compare         Operation = "compare"
	RestoreVersion  Operation = "restore-version"
	CustomRead      Operation = "custom-read"
	CustomUpdate    Operation = "custom-update"
	FileDownload    Operation = "file-download"
	FileUpload      Operation = "file-upload"
	FileDelete      Operation = "file-delete"
	ImportPreview   Operation = "import-preview"
	ImportApply     Operation = "import-apply"
	Export          Operation = "export"
	JobStart        Operation = "job-start"
	JobStatus       Operation = "job-status"
	JobResult       Operation = "job-result"
)

// Endpoint selects a resource capability. Key names a relation manager,
// registered action or custom command. Fields are the explicit field ceiling.
// An action declares every model field it writes. Its separate form belongs
// to the registered action. Operations without fields omit Fields.
type Endpoint struct {
	// Queue selects a named Laravel queue for JobStart only.
	Queue  string
	Kind   Operation
	Key    string
	Fields []string
	// Handle computes the projected result of CustomRead or the patch for
	// CustomUpdate. For JobStart it computes a deferred result from the
	// projected row. Updates and jobs must be retry-safe.
	Handle func(context.Context, Record) (map[string]any, error)
}

// Record supplies only authorized values to a custom handler. Values contains
// the current projection. Input holds the caller's proposed update.
type Record struct {
	// JobID identifies a durable background execution across retries.
	JobID    string
	ID       string
	Revision string
	Values   map[string]any
	Input    map[string]json.RawMessage
}

// Operation returns the stable permission and route name for this endpoint.
func (ep Endpoint) Operation() Operation {
	if ep.Key == "" {
		return ep.Kind
	}
	return ep.Kind + "." + Operation(ep.Key)
}

// AccessFields returns a fresh field ceiling including the explicit marker
// for an operation without fields. Empty persisted field sets always deny.
func (ep Endpoint) AccessFields() []string {
	if len(ep.Fields) == 0 {
		return []string{"$operation"}
	}
	return slices.Clone(ep.Fields)
}

// Paged reports whether PageSize caps the page or selection.
func (ep Endpoint) Paged() bool { return ep.Operation().Paged() }

// Paged reports whether a permission requires a positive size ceiling.
func (op Operation) Paged() bool {
	kind, _, _ := strings.Cut(string(op), ".")
	switch Operation(kind) {
	case List, RelationList, BulkAction, BulkUpdate, BulkDelete, BulkRestore, BulkForceDelete, Trash, History:
		return true
	default:
		return false
	}
}

// Extended reports whether the name has a supported endpoint shape. Actual
// availability still requires a matching declaration on the publication.
func (op Operation) Extended() bool {
	kind, key, hasKey := strings.Cut(string(op), ".")
	if hasKey && !identifier.Field.MatchString(key) {
		return false
	}
	switch Operation(kind) {
	case RelationList, RelationCreate, RelationUpdate, RelationAttach, RelationDetach, Action, BulkAction, CustomRead, CustomUpdate:
		return hasKey
	case JobStart, JobStatus, JobResult:
		return hasKey
	case FileDownload, FileUpload, FileDelete, ImportPreview, ImportApply, Export:
		return !hasKey
	case BulkUpdate, BulkDelete, Trash, Restore, ForceDelete, BulkRestore, BulkForceDelete, History, Compare, RestoreVersion:
		return !hasKey
	default:
		return false
	}
}

// Covers checks a complete enrolled grant before it is intersected with
// live policy. An absent grant is never a wildcard.
func (g *Restrictions) Covers(op Operation) bool {
	if g == nil || g.Disabled || !slices.Contains(g.Operations, op) || op != Delete && len(g.Fields[op]) == 0 {
		return false
	}
	if op.Paged() && g.PageSize <= 0 {
		return false
	}
	return op != List || g.Filters != nil && g.Sorts != nil
}

func normalizeLimit(p *Publication) error {
	if !slices.ContainsFunc(p.Endpoints, Endpoint.Paged) {
		return nil
	}
	if p.PageSize == 0 {
		p.PageSize = datagrid.DefaultPageSize
	}
	if p.PageSize < 1 || p.PageSize > datagrid.MaxPageSize {
		return errors.New("unsupported page size")
	}
	return nil
}

func (ep Endpoint) readOnly() bool {
	switch ep.Kind {
	case RelationList, Trash, History, Compare, CustomRead, FileDownload, JobStatus, JobResult:
		return true
	default:
		return false
	}
}

func (ep Endpoint) route(base string) (method, path string) {
	method = http.MethodPost
	switch {
	case ep.readOnly():
		method = http.MethodGet
	case ep.Kind == RelationUpdate || ep.Kind == CustomUpdate:
		method = http.MethodPatch
	case ep.Kind == ForceDelete || ep.Kind == FileDelete:
		method = http.MethodDelete
	}
	if ep.recordRoute() {
		base += "/{id}"
	}
	path = base + "/-/" + string(ep.Operation())
	if ep.Kind == RelationUpdate || ep.Kind == RelationAttach || ep.Kind == RelationDetach {
		path += "/{child}"
	}
	if ep.Kind == JobStatus || ep.Kind == JobResult {
		path += "/{job}"
	}
	return method, path
}

func (ep Endpoint) recordRoute() bool {
	switch ep.Kind {
	case ImportPreview, ImportApply, Export:
		return false
	default:
		return !ep.Paged() || ep.Kind == RelationList || ep.Kind == History
	}
}

// Ordinary CRUD paths use native static route precedence. Reject an
// extended endpoint shadowing a route in a different publication,
// including a concrete path that also matches the other route's record ID.
func (s *Server) checkEndpointPaths() error {
	for i := range s.routes {
		a := &s.routes[i]
		if a.ext.Kind == "" {
			continue
		}
		for j := range s.routes {
			b := &s.routes[j]
			if a.publication.Name == b.publication.Name || a.method != b.method {
				continue
			}
			if pathsOverlap(a.path, b.path) {
				return fmt.Errorf("api: overlapping publication routes %q and %q", a.path, b.path)
			}
		}
	}
	return nil
}

func pathsOverlap(a, b string) bool {
	left, right := strings.Split(a, "/"), strings.Split(b, "/")
	if len(left) != len(right) {
		return false
	}
	for i, part := range left {
		if part != right[i] && !strings.HasPrefix(part, "{") && !strings.HasPrefix(right[i], "{") {
			return false
		}
	}
	return true
}

func (e endpoint) extended(ep Endpoint) (endpoint, error) {
	e.ext, e.operation = ep, ep.Operation()
	if !e.operation.Extended() || !identifier.Resource.MatchString(string(ep.Kind)) {
		return e, fmt.Errorf("unknown operation %q", e.operation)
	}
	p := e.publication
	if !slices.Contains(p.Guest, e.operation) && (p.Authenticate == nil || p.Authorize == nil) {
		return e, fmt.Errorf("%s requires authentication and authorization", e.operation)
	}
	e.method, e.path = ep.route(p.Path)
	if err := e.validateEndpoint(); err != nil {
		return e, fmt.Errorf("%s: %w", e.operation, err)
	}
	return e, nil
}

func (e endpoint) validateEndpoint() error {
	ep := e.ext
	if ep.Queue != "" && (ep.Kind != JobStart || !validJobQueue(ep.Queue)) {
		return errors.New("only job starts accept a queue name")
	}
	if (ep.Kind == CustomRead || ep.Kind == CustomUpdate || ep.Kind == JobStart) != (ep.Handle != nil) {
		return errors.New("only custom commands and job starts require a handler")
	}
	if ep.privateArtifact() && slices.Contains(e.publication.Guest, e.operation) && e.publication.GuestID == nil {
		return errors.New("guest artifacts require GuestID")
	}
	for i, f := range ep.Fields {
		if !identifier.Field.MatchString(f) || slices.Contains(ep.Fields[:i], f) {
			return fmt.Errorf("invalid field %q", f)
		}
	}
	switch ep.Kind {
	case RelationAttach, RelationDetach, BulkDelete, Restore, ForceDelete, BulkRestore, BulkForceDelete, JobStatus:
		if ep.Fields != nil {
			return errors.New("operation does not take fields")
		}
	case Action, BulkAction:
		if ep.Fields != nil && len(ep.Fields) == 0 {
			return errors.New("empty action outputs")
		}
	default:
		if len(ep.Fields) == 0 {
			return errors.New("explicit fields required")
		}
	}
	switch ep.Kind {
	case RelationList, RelationCreate, RelationUpdate, RelationAttach, RelationDetach:
		return e.validateRelation()
	case History, Compare, RestoreVersion:
		return e.validateHistory()
	case FileDownload, FileUpload, FileDelete:
		return e.validateFile()
	case ImportPreview, ImportApply, Export:
		return e.validateTransfer()
	case JobStart, JobStatus, JobResult:
		return e.validateJob()
	default:
		return e.validateCommand()
	}
}

func (e *endpoint) narrowEndpoint(rules *Restrictions, keys []string) error {
	ep := &e.ext
	if keys != nil {
		effective := intersect(ep.AccessFields(), keys)
		if len(effective) == 0 {
			return resource.ErrForbidden
		}
		if len(ep.Fields) > 0 {
			ep.Fields = effective
		}
	}
	if ep.Paged() && rules.PageSize > 0 {
		e.publication.PageSize = min(e.publication.PageSize, rules.PageSize)
	}
	return nil
}

func (e endpoint) runEndpoint(r *web.Request) (result, error) {
	switch e.ext.Kind {
	case RelationList, RelationCreate, RelationUpdate, RelationAttach, RelationDetach:
		return e.runRelation(r)
	case History, Compare, RestoreVersion:
		return e.runHistory(r)
	case FileDownload, FileUpload, FileDelete:
		return e.runFile(r)
	case ImportPreview, ImportApply, Export:
		return e.runTransfer(r)
	case JobStart, JobStatus, JobResult:
		return e.runJob(r)
	default:
		return e.runCommand(r)
	}
}

func input(r *web.Request, target any) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
		r.Body == nil || r.URL.RawQuery != "" {
		return resource.ErrInvalidQuery
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(body) > limit || len(body) == 0 || strings.TrimSpace(string(body)) == "null" ||
		jsonv2.Unmarshal(body, target, jsonv2.RejectUnknownMembers(true)) != nil {
		return resource.ErrInvalidQuery
	}
	return nil
}
