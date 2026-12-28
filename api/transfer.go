package api

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/exporting"
	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/modules/crud"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

type transferModel interface {
	APIImport(fields []string, apply bool) (laravelmodel.Importable, error)
	APIExport(fields []string) (laravelmodel.Exportable, error)
}

func (e endpoint) validateTransfer() error {
	m, ok := e.model.(transferModel)
	if !ok {
		return resource.ErrForbidden
	}
	if e.operation == Export {
		_, err := m.APIExport(e.ext.Fields)
		return err
	}
	if e.operation == ImportApply {
		if e.journal == nil {
			return errors.New("import apply requires a journal")
		}
		if !slices.ContainsFunc(e.publication.Endpoints, func(ep Endpoint) bool {
			return ep.Kind == ImportPreview && len(ep.Fields) == len(e.ext.Fields) &&
				len(intersect(ep.Fields, e.ext.Fields)) == len(ep.Fields)
		}) {
			return errors.New("import apply requires a preview with the same input fields")
		}
	}
	_, err := m.APIImport(e.ext.Fields, e.operation == ImportApply)
	return err
}

func (e endpoint) limitTransfer(r *web.Request, next web.Next) *web.Response {
	m, ok := e.model.(laravelmodel.Importable)
	if !ok || m.ImportMaxBytes() <= 0 {
		return failure(resource.ErrForbidden)
	}
	panelweb.LimitUpload(r, panelweb.UploadRoute(e.path, nil, m.ImportMaxBytes()))
	return next(r)
}

func (e endpoint) runTransfer(r *web.Request) (result, error) {
	m, ok := e.model.(transferModel)
	if !ok {
		return result{}, resource.ErrForbidden
	}
	if e.operation == Export {
		return e.runExport(r, m)
	}
	if len(r.Header.Values("Content-Type")) != 1 || r.URL.RawQuery != "" {
		return result{}, resource.ErrInvalidQuery
	}
	owner, err := e.transferOwner(r)
	if err != nil {
		return result{}, err
	}
	writable := slices.ContainsFunc(e.publication.Endpoints, func(ep Endpoint) bool { return ep.Kind == ImportApply })
	imp, err := m.APIImport(e.ext.Fields, writable)
	if err != nil {
		// Narrowing removed a required input, match key or currency.
		return result{}, resource.ErrForbidden
	}
	ctx := importing.WithAPIOwner(r.Context(), owner)
	return e.runImport(r.WithContext(ctx), imp)
}

func (e endpoint) runImport(r *web.Request, m laravelmodel.Importable) (result, error) {
	if e.operation == ImportApply {
		apply, err := m.PrepareImportApply(r.Context())
		if err != nil {
			return result{}, err
		}
		report, err := crud.ReadImportApply(r, m.ImportMaxBytes(), apply)
		if err != nil {
			return result{}, importError(err)
		}
		return result{status: http.StatusOK, body: map[string]int{
			"total": report.Total, "created": report.Created, "updated": report.Updated, "unchanged": report.Unchanged,
		}}, nil
	}
	preview, err := m.PrepareImport(r.Context())
	if err != nil {
		return result{}, err
	}
	p, err := crud.ReadImport(r, m.ImportMaxBytes(), preview)
	if err != nil {
		return result{}, importError(err)
	}
	// Keep headers, samples, values, per-row outcomes and host validation
	// messages out of both JSON and the optional host response formatter.
	out := map[string]any{
		"mapping": p.Mapping, "ready": p.Ready, "total": p.Total,
		"create": p.Create, "update": p.Update, "invalid": p.Invalid, "conflicts": p.Conflicts,
	}
	if p.Confirmation != "" {
		out["confirmation"] = p.Confirmation
	}
	return result{status: http.StatusOK, body: out}, nil
}

func importError(err error) error {
	switch {
	case errors.Is(err, importing.ErrStale):
		return resource.ErrInvalidConfirmation
	case errors.Is(err, importing.ErrInvalid):
		return &resource.ValidationError{}
	default:
		return err
	}
}

func (e endpoint) runExport(r *web.Request, m transferModel) (result, error) {
	var in struct {
		Format excel.Format    `json:"format"`
		Fields json.RawMessage `json:"fields"`
	}
	if err := input(r, &in); err != nil {
		return result{}, err
	}
	keys := e.ext.Fields
	var selected []string
	if in.Fields != nil {
		if jsonv2.Unmarshal(in.Fields, &selected) != nil || len(selected) == 0 {
			return result{}, resource.ErrInvalidQuery
		}
		for _, key := range selected {
			if !slices.Contains(keys, key) {
				return result{}, resource.ErrForbidden
			}
		}
		keys = selected
	}
	exp, err := m.APIExport(keys)
	if err != nil {
		return result{}, err
	}
	file, err := exporting.Prepare(r.Context(), exp, exporting.Request{Format: in.Format, Fields: selected}, "")
	if errors.Is(err, laravelmodel.ErrExportLimit) {
		return result{}, &resource.ValidationError{}
	}
	if err != nil {
		return result{}, err
	}
	r.AfterResponse(func() { _ = file.Close() })
	response := web.StreamDownload(file.Name, func(dst io.Writer) error {
		_, err := io.Copy(dst, file)
		return err
	}).WithHeader("Content-Type", file.ContentType).WithHeader("X-Content-Type-Options", "nosniff").
		WithHeader("X-Flint-Export-Rows", strconv.Itoa(file.Rows))
	return result{response: response}, nil
}
