package operations

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"go.laravel.com/config"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/exporting"
	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	admincrud "github.com/gratiflow/flint-go/internal/modules/crud"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	operationDetail      = operationsPath + "/{id}"
	commandHeader        = "Idempotency-Key"
	operationScopeHeader = "X-Flint-Operation-Scope"
)

func Bind(m panelweb.Module, host Host, resources map[string]laravelmodel.Compiled) (panelweb.Module, *Service, error) {
	pkg, ok := m.Package.(Package)
	if !ok {
		return m, nil, errors.New("flint: invalid background operations package")
	}
	if _, conflict := resources["operations"]; conflict {
		return m, nil, errors.New("flint: background operations reserve /operations")
	}
	if !host.HasAuthPolicy() {
		return m, nil, errors.New("flint: background operations require Config.Authorize or Access")
	}
	if err := validateExternalSources(pkg.cfg.ExternalSources); err != nil {
		return m, nil, err
	}
	p := &Service{cfg: pkg.cfg, host: host, resources: resources}
	pkg.service = p
	m.Package = pkg
	m = panelweb.CloneModule(m)
	share := m.Share
	m.Share = func(r *web.Request, state *panelweb.PanelState) error {
		if err := p.shareOperations(r, state); err != nil {
			return err
		}
		if share != nil {
			return share(r, state)
		}
		return nil
	}
	m.Slots = append(m.Slots, panelweb.Slot{ID: ModuleID, Position: panelweb.SlotHeader, Order: 5})
	m.Routes = append(m.Routes, p.operationRoutes()...)
	for _, key := range slices.Sorted(maps.Keys(resources)) {
		model := resources[key]
		if exp, ok := model.(laravelmodel.Exportable); ok && exp.CanQueueExport() {
			m.Routes = append(m.Routes, panelweb.Route{
				Method: http.MethodPost, Path: "/" + key + "/export/queue", Handler: p.exportCommand(key),
			})
		}
		if imp, ok := model.(laravelmodel.Importable); ok && imp.CanQueueImport() {
			limit := imp.ImportMaxBytes()
			m.Routes = append(m.Routes, panelweb.UploadRoute("/"+key+"/import/preview/queue", p.previewCommand(key, limit), limit))
		}
	}
	return m, p, nil
}

func (p *Service) operationRoutes() []panelweb.Route {
	routes := []panelweb.Route{
		(panelweb.Route{
			Method: http.MethodGet, Path: operationsPath, Page: operationsPage, Handler: p.operationsIndex,
			Authorize: func(r *web.Request) error { _, err := p.operationOwner(r.Context()); return err },
		}).
			WithNavigation(panelweb.Navigation{
				ID:    ModuleID,
				Title: "My operations", Titles: map[string]string{"ru": "Мои операции"}, Hidden: true,
			}),
		panelweb.FileRoute(operationDetail, p.singleOperation, false),
		panelweb.FileRoute(operationDetail+"/download", p.downloadOperation, false),
		panelweb.FileRoute(operationDetail+"/preview", p.previewResult, false),
		panelweb.FileRoute(operationDetail+"/report", p.reportResult, false),
		{Method: http.MethodPost, Path: operationDetail + "/stop", Handler: p.stopMCP},
		{Method: http.MethodPost, Path: operationDetail + "/read", Handler: p.markOperation},
		{Method: http.MethodPost, Path: operationDetail + "/dismiss", Handler: p.dismissOperation},
		{Method: http.MethodPost, Path: operationDetail + "/remap", Handler: p.remapCommand},
		{Method: http.MethodPost, Path: operationDetail + "/apply", Handler: p.applyCommand},
	}
	if len(p.cfg.ExternalSources) > 0 {
		panelweb.PrepareRoute(&routes[0], prepareCenter)
		routes = append(routes, p.externalRoutes()...)
	}
	return routes
}

func (p *Service) shareOperations(r *web.Request, state *panelweb.PanelState) error {
	if request, ok := r.Context().Value(centerKey{}).(*centerRequest); ok {
		// Share the exact same counts, including missing sources, as the
		// document. Never issue a second provider read for this request.
		request.available = panelweb.StateData(state).Destinations
		request.data, request.failure = p.centerData(r, request)
		if request.failure == nil && r.URL.Query().Get("list") != "1" {
			state.Props[panelweb.OperationCenterProp] = request.summary
		}
		return nil
	}
	// List requests read their own counts after the scope check in operationsIndex.
	if state.Destination == ModuleID && r.URL.Query().Get("list") == "1" {
		return nil
	}
	ctx := r.Context()
	var owner operationOwner
	var err error
	if len(p.cfg.ExternalSources) == 0 {
		owner, err = p.operationOwner(ctx)
	} else {
		ctx, owner, err = p.operationActor(ctx)
	}
	if panelweb.UnavailableOwner(err) || err != nil && p.cfg.Scope != nil {
		return nil
	}
	if err != nil {
		return err
	}
	active, unread, err := operationCounts(panelstore.OperationWriter(ctx), owner)
	if err != nil {
		return err
	}
	counts := centerCounts{active: active, unread: unread}
	for _, source := range p.cfg.ExternalSources {
		counts.read(ctx, source, owner.externalActor(), ExternalQuery{})
	}
	state.Props[panelweb.OperationCenterProp] = counts.props(p.host.URL(operationsPath), operationScopeTag(ctx, owner))
	return nil
}

// Detect stale tabs without exposing the principal or partition. The tag never grants access.
func operationScopeTag(ctx context.Context, owner operationOwner) string {
	return operationTag(ctx, "flint/operations/v1/"+owner.key)
}

func operationTag(ctx context.Context, key string) string {
	mac := hmac.New(sha256.New, []byte(config.From(ctx).App.Key))
	_, _ = mac.Write([]byte(key))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c centerCounts) props(url, scope string) inertia.Props {
	data := inertia.Props{opURL: url, "scope": scope, "active": c.active, opUnread: c.unread}
	if c.partial {
		data["partial"] = true
	}
	return data
}

type operationView struct {
	StopURL string `json:"stopUrl,omitempty"`
	Operation
	Title       string            `json:"title,omitempty"`
	Titles      map[string]string `json:"titles,omitempty"`
	ReadURL     string            `json:"readUrl,omitempty"`
	DismissURL  string            `json:"dismissUrl,omitempty"`
	DownloadURL string            `json:"downloadUrl,omitempty"`
	PreviewURL  string            `json:"previewUrl,omitempty"`
	RemapURL    string            `json:"remapUrl,omitempty"`
	ApplyURL    string            `json:"applyUrl,omitempty"`
	ReportURL   string            `json:"reportUrl,omitempty"`
	DetailURL   string            `json:"detailUrl,omitempty"`
	CancelURL   string            `json:"cancelUrl,omitempty"`
	RetryURL    string            `json:"retryUrl,omitempty"`
}

func (p *Service) operationView(op Operation) operationView {
	base := p.host.URL(operationsPath + "/" + op.ID)
	v := operationView{Operation: op, ReadURL: base + "/read"}
	if op.Kind == mcpKind && (op.Status == OperationQueued || op.Status == OperationRunning) {
		v.StopURL = base + "/stop"
	}
	if dismissibleOperation(op.Status) {
		v.DismissURL = base + "/dismiss"
	}
	model := p.resources[op.Resource]
	if model == nil {
		return v
	}
	def := model.Definition()
	v.Title, v.Titles = def.Title, def.Titles
	if op.Status != OperationReady || op.Code == appliedUnavailable {
		return v
	}
	switch op.Kind {
	case exportKind:
		if exp, ok := model.(laravelmodel.Exportable); ok && exp.CanQueueExport() {
			v.DownloadURL = base + "/download"
		}
	case previewKind:
		if imp, ok := model.(laravelmodel.Importable); ok && imp.CanQueueImport() {
			v.PreviewURL = base + "/preview"
			if op.Superseded {
				return v
			}
			v.RemapURL = base + "/remap"
			if imp.CanApplyImport() {
				v.ApplyURL = base + "/apply"
			}
		}
	case applyKind:
		if imp, ok := model.(laravelmodel.Importable); ok && imp.CanQueueImport() && imp.CanApplyImport() {
			v.ReportURL = base + "/report"
		}
	}
	return v
}

func (p *Service) operationsIndex(r *web.Request) *web.Response {
	request, ok := r.Context().Value(centerKey{}).(*centerRequest)
	if !ok {
		request = &centerRequest{}
	}
	if request.data == nil && request.failure == nil {
		request.data, request.failure = p.centerData(r, request)
	}
	if request.failure != nil {
		return request.failure
	}
	if r.URL.Query().Get("list") == "1" {
		return operationJSON(request.data)
	}
	return inertia.Render(operationsPage, inertia.Props{"operations": request.data})
}

func scopeFailure(r *web.Request, scope string) *web.Response {
	if values, present := r.Header[operationScopeHeader]; present && (len(values) != 1 || values[0] != scope) {
		return operationJSON(map[string]string{opCode: "operation_scope_changed"}).WithStatus(http.StatusForbidden)
	}
	return nil
}

func (p *Service) centerData(r *web.Request, request *centerRequest) (inertia.Props, *web.Response) {
	ctx, owner, err := p.operationActor(r.Context())
	if err != nil {
		return nil, operationError(err)
	}
	scope := operationScopeTag(ctx, owner)
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	if failure := scopeFailure(r, scope); failure != nil && query.Get("list") == "1" {
		return nil, failure
	}
	if len(p.cfg.ExternalSources) > 0 && (queryErr != nil || len(query["after"]) > 1) {
		return nil, operationError(resource.ErrInvalidQuery)
	}
	page, err := p.readCenter(ctx, owner, query.Get("after"), request)
	if err != nil {
		return nil, operationError(err)
	}
	centerURL := p.host.URL(operationsPath)
	request.summary = page.counts.props(centerURL, scope)
	data := maps.Clone(request.summary)
	data["items"] = page.items
	if page.next != "" {
		data["next"] = centerURL + "?list=1&after=" + url.QueryEscape(page.next)
	}
	return data, nil
}

func (p *Service) singleOperation(r *web.Request) *web.Response {
	op, err := p.ReadOperation(r.Context(), r.PathValue("id"))
	if err != nil {
		return operationError(err)
	}
	return operationJSON(p.operationView(op))
}

func (p *Service) markOperation(r *web.Request) *web.Response {
	if err := p.MarkOperationRead(r.Context(), r.PathValue("id")); err != nil {
		return operationError(err)
	}
	return p.singleOperation(r)
}

func (p *Service) dismissOperation(r *web.Request) *web.Response {
	if err := p.DismissOperation(r.Context(), r.PathValue("id")); err != nil {
		return operationError(err)
	}
	return operationJSON(map[string]bool{"dismissed": true})
}

func (p *Service) downloadOperation(r *web.Request) *web.Response {
	file, err := p.OpenExport(r.Context(), r.PathValue("id"))
	if err != nil {
		return p.downloadError(r, err)
	}
	return streamOperation(r, file)
}

func (p *Service) downloadError(r *web.Request, err error) *web.Response {
	if !r.ExpectsJSON() &&
		(errors.Is(err, ErrExportStale) || errors.Is(err, ErrOperationExpired) || panelweb.UnavailableOwner(err)) {
		message := "The file is no longer available. Request a new export."
		if panelweb.NoticeLocale(r) == "ru" {
			message = "Файл больше недоступен. Запросите новый экспорт."
		}
		if panelweb.FlashNotice(r, panelweb.Notice(r, "warning", message)) {
			return web.Redirect(p.host.URL(operationsPath)).WithStatus(http.StatusSeeOther)
		}
	}
	return operationError(err)
}

func streamOperation(r *web.Request, file *ExportDownload) *web.Response {
	r.AfterResponse(func() { _ = file.Close() })
	return web.StreamDownload(file.Name, func(dst io.Writer) error { _, err := io.Copy(dst, file); return err }).
		WithHeader("Content-Type", file.ContentType).WithHeader("Cache-Control", "private, no-store").
		WithHeader("Content-Length", strconv.FormatInt(file.Size, 10)).
		WithHeader("X-Content-Type-Options", "nosniff")
}

func (p *Service) exportCommand(key string) web.Handler {
	return func(r *web.Request) *web.Response {
		req, err := admincrud.ExportRequest(r)
		if err != nil {
			return operationError(err)
		}
		return acceptedOperation(p.queueExport(r.Context(), key, QueueExportRequest{
			Request: req, IdempotencyKey: r.Header.Get(commandHeader),
		}, r.PostForm.Get("exportContext"), true))
	}
}

func (p *Service) previewCommand(key string, limit int64) web.Handler {
	return func(r *web.Request) *web.Response {
		var op Operation
		_, err := admincrud.ReadImport(r, limit, func(req importing.Request) (ImportPreview, error) {
			var err error
			op, err = p.queuePreview(r.Context(), key, QueueImportPreviewRequest{
				Request: req, IdempotencyKey: r.Header.Get(commandHeader),
			}, true)
			return ImportPreview{}, err
		})
		return acceptedOperation(op, err)
	}
}

func (p *Service) remapCommand(r *web.Request) *web.Response {
	var body struct {
		Mapping map[string]int `json:"mapping"`
	}
	if !r.IsJSON() || r.JSONInto(&body) != nil || body.Mapping == nil {
		return operationError(importing.ErrInvalid)
	}
	return acceptedOperation(p.queuePreview(r.Context(), "", QueueImportPreviewRequest{
		IdempotencyKey: r.Header.Get(commandHeader),
		PreviewID:      r.PathValue("id"), Request: importing.Request{Mapping: body.Mapping},
	}, true))
}

func (p *Service) applyCommand(r *web.Request) *web.Response {
	var req struct {
		Confirmed bool `json:"confirmed"`
	}
	if !r.IsJSON() || r.JSONInto(&req) != nil || !req.Confirmed {
		return operationError(importing.ErrInvalid)
	}
	return acceptedOperation(p.queueImportApply(r.Context(), r.PathValue("id"), QueueImportApplyRequest{
		Confirmed: true, IdempotencyKey: r.Header.Get(commandHeader),
	}, true))
}

func (p *Service) previewResult(r *web.Request) *web.Response {
	out, err := p.ReadImportPreview(r.Context(), r.PathValue("id"))
	if err != nil {
		return operationError(err)
	}
	return operationJSON(out)
}

func (p *Service) reportResult(r *web.Request) *web.Response {
	out, err := p.ReadImportReport(r.Context(), r.PathValue("id"))
	if err != nil {
		return operationError(err)
	}
	return operationJSON(out)
}

func operationJSON(value any) *web.Response {
	return web.JSON(value).WithHeader("Cache-Control", "private, no-store")
}

func acceptedOperation(op Operation, err error) *web.Response {
	if err != nil {
		return operationError(err)
	}
	return operationJSON(op).WithStatus(http.StatusAccepted)
}

func operationError(err error) *web.Response {
	var status int
	code := operationFailure(err)
	switch {
	case errors.Is(err, rbac.ErrUnavailable):
		status = http.StatusServiceUnavailable
	case panelweb.UnavailableOwner(err):
		status = http.StatusForbidden
	case errors.Is(err, resource.ErrNotFound), errors.Is(err, panel.ErrOperationUnavailable):
		status = http.StatusNotFound
	case errors.Is(err, ErrOperationExpired):
		status, code = http.StatusGone, OperationExpired
	case errors.Is(err, ErrExportStale):
		status, code = http.StatusConflict, opStale
	case errors.Is(err, ErrOperationConflict), errors.Is(err, importing.ErrStale), errors.Is(err, ErrOperationPending),
		errors.Is(err, exporting.ErrSelectionChanged):
		status = http.StatusConflict
	case errors.Is(err, laravelmodel.ErrExportLimit), errors.Is(err, importing.ErrLimit):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, importing.ErrInvalid), errors.Is(err, resource.ErrInvalidQuery):
		status = http.StatusUnprocessableEntity
	default:
		return web.Fail(err)
	}
	return operationJSON(map[string]string{opCode: code}).WithStatus(status)
}
