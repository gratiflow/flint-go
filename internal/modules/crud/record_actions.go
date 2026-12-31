package crud

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

type actionDescription struct {
	resource.RecordActionInfo
	BulkURL  string `json:"bulkUrl,omitempty"`
	BulkOnly bool   `json:"bulkOnly,omitempty,omitzero"`
}

// DescribeAction supplies the same URLs to a custom page as to the resource list.
func DescribeAction(
	r *web.Request, model laravelmodel.Compiled, key string, rows []resource.RevisionedID,
) (*resource.ActionDescriptor, error) {
	actions, ok := model.(laravelmodel.ActionExecutable)
	if !ok {
		return nil, resource.ErrNotFound
	}
	d, err := actions.DescribeAction(r, key, rows)
	if err != nil || d == nil {
		return d, err
	}
	h := resourceHandler{base: "/" + model.Definition().Key, targets: panelweb.ResourceTargets(model, model.Definition().Key)}
	d.CollectionURL = h.indexURL(r)
	for i, row := range d.Rows {
		if !row.Stale {
			d.Rows[i].URL = h.actionURL(r, row.ID, key)
		}
	}
	d.BulkURL = h.bulkActionURL(r, d.Action)
	h.attachActionChoicesURL(r, &d.Action)
	return d, nil
}

func (h resourceHandler) attachActionChoicesURL(r *web.Request, info *resource.RecordActionInfo) {
	if info.Form == nil || !info.Form.HasResolver && len(info.Form.ChoiceSearch) == 0 {
		return
	}
	form := *info.Form
	if len(form.ChoiceSearch) > 0 {
		form.ChoicesURL = h.collectionURL(r) + "/actions/" + info.Key + "/choices"
	}
	if form.HasResolver {
		form.ResolveURL = panelweb.MutationURL(r.Context(), h.collectionURL(r)+"/action-forms/"+info.Key)
	}
	info.Form = &form
}

func (h resourceHandler) actionURL(r *web.Request, id, key string) string {
	return panelweb.MutationURL(r.Context(), h.recordURL(r, id)+"/actions/"+key)
}

func (h resourceHandler) bulkActionURL(r *web.Request, info resource.RecordActionInfo) string {
	if !info.Bulk {
		return ""
	}
	return panelweb.MutationURL(r.Context(), h.collectionURL(r)+"/bulk-actions/"+info.Key)
}

func (h resourceHandler) putActionLinks(r *web.Request, row *panelweb.ResourceListRow, record resource.Record) {
	for _, state := range record.RecordActions {
		url := h.actionURL(r, record.ID, state.Key)
		if h.widget.BulkOnly(state.Key) {
			url = h.bulkActionURL(r, resource.RecordActionInfo{Key: state.Key, Bulk: true})
		}
		if url == "" {
			continue
		}
		row.RecordActions = append(row.RecordActions, panelweb.RecordActionLink{RecordActionState: state, URL: url})
		row.Revision = record.Revision
	}
}

// Share a form once per page. An action hidden by every row gets no metadata.
func (h resourceHandler) putRecordActions(r *web.Request, props inertia.Props, rows []panelweb.ResourceListRow) {
	actionsCap, ok := h.actions()
	if !ok || !actionsCap.HasActions() {
		return
	}
	var actions []actionDescription
	scroll := h.resource.Pagination().Style == datagrid.LoadMore
	seen := map[string]bool{}
	include := func(row panelweb.ResourceListRow) {
		for i, link := range row.RecordActions {
			if seen[link.Key] {
				continue
			}
			seen[link.Key] = true
			info, ok := actionsCap.RecordActionInfo(link.Key)
			if !ok {
				continue
			}
			h.attachActionChoicesURL(r, &info)
			description := actionDescription{RecordActionInfo: info, BulkOnly: h.widget.BulkOnly(link.Key)}
			if scroll {
				// Inertia merges only gridScroll.data on subsequent pages.
				// A policy can grant this action for the first time on any page.
				row.RecordActions[i].Description = &info
			}
			description.BulkURL = h.bulkActionURL(r, info)
			actions = append(actions, description)
		}
	}
	for _, row := range rows {
		include(row)
	}
	if focused, ok := props["openRecord"].(panelweb.ResourceListRow); ok {
		include(focused)
	}
	if len(actions) > 0 {
		props["recordActions"] = actions
	}
}

func (h resourceHandler) putCollectionActions(
	r *web.Request, props inertia.Props, q resource.Query, rows []panelweb.ResourceListRow, records []resource.Record,
) error {
	ca, ok := h.resource.(laravelmodel.CollectionActionExecutable)
	if !ok || !ca.HasCollectionActions() {
		return nil
	}
	items, err := ca.AuthorizedCollectionActions(r)
	if err != nil {
		return err
	}
	if h.targets.CustomList {
		// DirectView and record navigation can render the native index even
		// when the actual list lives in a host handler.
		items = slices.DeleteFunc(items, func(a laravelmodel.CollectionActionInfo) bool { return len(a.Selection) != 0 })
	}
	if len(items) == 0 {
		return nil
	}
	for i := range items {
		if err := h.bindCollectionAction(r, &items[i], q); err != nil {
			return err
		}
		if slices.Contains(items[i].Selection, laravelmodel.SelectedRows) {
			for j := range rows {
				rows[j].Revision = records[j].Revision
			}
		}
	}
	props["collectionActions"] = items
	return nil
}

func (h resourceHandler) runCollectionAction(r *web.Request) *web.Response {
	if commands, ok := h.resource.(laravelmodel.CollectionCommands); ok && commands.UsesCollectionCommand(r.PathValue("action")) {
		return h.runCollectionCommand(r, commands)
	}
	ca, ok := h.resource.(laravelmodel.CollectionActionExecutable)
	if !ok {
		return h.resourceError(r, resource.ErrNotFound)
	}
	var payload struct {
		Values    map[string]json.RawMessage `json:"values"`
		Confirmed bool                       `json:"confirmed"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		parsed, invalid := panelweb.ReadJSON[struct {
			Values    map[string]json.RawMessage `json:"values"`
			Confirmed bool                       `json:"confirmed"`
		}](r)
		if invalid != nil {
			return invalid
		}
		payload = parsed
	}
	key := r.PathValue("action")
	effect, err := ca.ExecuteCollectionAction(r, key, payload.Values, payload.Confirmed)
	if err != nil {
		var ve *resource.ValidationError
		if errors.As(err, &ve) {
			return web.JSON(map[string]any{"errors": ve.Fields}).WithStatus(http.StatusUnprocessableEntity)
		}
		return h.resourceError(r, err)
	}
	h.logCollectionAction(r, key)
	return h.collectionEffectResponse(r, effect, h.indexURL(r))
}

func (h resourceHandler) logCollectionAction(r *web.Request, key string) {
	if journal, actor, source := laravelmodel.ExportJournal(r.Context()); journal != nil &&
		actor.Namespace != "" && actor.Subject != "" {
		ev := audit.Event("collection.action").
			Subject(h.resource.Definition().Key, key).
			Actor(actor).
			Source(source).
			Action(key).
			Outcome(audit.Success)
		_ = journal.Log(r.Context(), ev)
	}
}

func (h resourceHandler) collectionEffectResponse(r *web.Request, effect resource.ActionEffect, location string) *web.Response {
	out := map[string]any{"ok": true}
	if h.widget != nil && effect.Committed && effect.OperationID == "" {
		out["committed"] = true
	}
	if location != "" {
		out[locationKey] = location
	}
	if effect != (resource.ActionEffect{}) {
		out["effect"] = encodeDownload(effect)
	}
	if effect.Notice != "" {
		tone := effect.Tone
		if tone == "" {
			tone = "success"
		}
		out["notification"] = panelweb.Notice(r, tone, effect.Notice)
	}
	return web.JSON(out)
}

func (h resourceHandler) resolveActionForm(r *web.Request) *web.Response {
	input, invalid := panelweb.ReadJSON[laravelmodel.ActionFormRequest](r)
	if invalid != nil {
		return invalid
	}
	input.Request = r
	ctx := panelweb.WithNoticeLocale(r, panelweb.NoticeLocale(r))
	state, err := h.operations.ResolveActionForm(ctx, r.PathValue("action"), input)
	if err != nil {
		return h.resourceError(r, err)
	}
	return web.JSON(state)
}

func (h resourceHandler) runRecordAction(r *web.Request) *web.Response {
	command, invalid := panelweb.ReadJSON[struct {
		Revision  string                     `json:"revision"`
		Values    map[string]json.RawMessage `json:"values"`
		Confirmed bool                       `json:"confirmed"`
	}](r)
	if invalid != nil {
		return invalid
	}
	return h.executeAction(r, laravelmodel.ActionRequest{
		Key: r.PathValue("action"), Records: []resource.RevisionedID{{ID: r.PathValue("id"), Revision: command.Revision}},
		Raw: command.Values, Confirmed: command.Confirmed,
	})
}

func (h resourceHandler) runBulkAction(r *web.Request) *web.Response {
	actions, ok := h.actions()
	if !ok {
		return h.resourceError(r, resource.ErrNotFound)
	}
	if !actions.RecordActionActive(r.Context(), r.PathValue("action")) {
		return h.resourceError(r, resource.ErrNotFound)
	}
	command, invalid := panelweb.ReadJSON[struct {
		Records   []resource.RevisionedID    `json:"records"`
		Values    map[string]json.RawMessage `json:"values"`
		Confirmed bool                       `json:"confirmed"`
	}](r)
	if invalid != nil {
		return invalid
	}
	return h.executeAction(r, laravelmodel.ActionRequest{
		Key: r.PathValue("action"), Records: command.Records, Raw: command.Values, Confirmed: command.Confirmed, Bulk: true,
	})
}

func (h resourceHandler) executeAction(r *web.Request, input laravelmodel.ActionRequest) *web.Response {
	actions, ok := h.actions()
	if !ok {
		return h.resourceError(r, resource.ErrNotFound)
	}
	// JSON mutations skip the Inertia page that normally binds the locale.
	ctx := panelweb.WithNoticeLocale(r, panelweb.NoticeLocale(r))
	input.Request = r
	outcome, err := actions.ExecuteAction(ctx, input)
	if err != nil {
		if errors.Is(err, rbac.ErrUnavailable) {
			return h.resourceError(r, err)
		}
		var conflict *resource.ConflictError
		if input.Bulk && errors.Is(err, resource.ErrInvalidQuery) {
			return panelweb.CodedResponseError(r, http.StatusBadRequest, "invalid_selection", "Select valid records.")
		}
		if input.Bulk && (errors.As(err, &conflict) || errors.Is(err, resource.ErrNotFound)) {
			return panelweb.CodedResponseError(r, http.StatusConflict, "records_changed",
				"The selection changed. No records were updated.")
		}
		return h.resourceError(r, err)
	}
	if outcome.Effect != nil {
		return h.actionEffectResponse(r, *outcome.Effect)
	}
	if outcome.Changed == 0 {
		return mutationResult(r, h.indexURL(r), false, "")
	}
	if input.Bulk {
		return h.mutationSuccess(r, h.indexURL(r), "Selected records updated.")
	}
	return h.mutationSuccess(r, h.indexURL(r), "Record updated.")
}

func encodeDownload(eff resource.ActionEffect) resource.ActionEffect {
	if eff.Download != nil && len(eff.Download.Data) > 0 && eff.Download.DataBase64 == "" {
		dl := *eff.Download
		dl.DataBase64 = base64.StdEncoding.EncodeToString(dl.Data)
		dl.Data = nil
		eff.Download = &dl
	}
	return eff
}

func (h resourceHandler) actionEffectResponse(r *web.Request, eff resource.ActionEffect) *web.Response {
	eff = encodeDownload(eff)
	location := h.indexURL(r)
	if eff.RedirectURL != "" {
		location = eff.RedirectURL
	}
	tone := eff.Tone
	if tone == "" {
		tone = "success"
	}
	payload := map[string]any{
		locationKey: location,
		"effect":    eff,
	}
	if h.widget != nil && eff.Committed && eff.OperationID == "" {
		payload["committed"] = true
	}
	if eff.Notice != "" {
		payload["notification"] = panelweb.Notice(r, tone, eff.Notice)
	}
	return web.JSON(payload)
}

func (h resourceHandler) actionChoices(r *web.Request) *web.Response {
	actions, ok := h.actions()
	if !ok {
		return h.resourceError(r, resource.ErrNotFound)
	}
	query := r.URL.Query()
	choices, err := laravelmodel.TargetChoices(r.Context(), actions, r.PathValue("action"),
		query.Get("field"), query.Get("q"), query["id"])
	if err != nil {
		return h.resourceError(r, err)
	}
	return web.JSON(struct {
		Choices []resource.Choice `json:"choices"`
	}{Choices: choices})
}
