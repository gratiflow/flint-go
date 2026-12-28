package servicekeys

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	keys "github.com/assurrussa/api"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const (
	pageName     = "Flint/Settings/ServiceKeys"
	settingsPath = "/settings/service-keys"
	destination  = "flint.service-keys"
	day          = 24 * time.Hour
	pageSize     = 20
)

// Permission is a panel permission, independent of all machine scopes.
type Permission string

const (
	View   Permission = "view"
	Manage Permission = "manage"
)

type screen struct {
	service   *Service
	authorize func(context.Context, Permission) error
}

// Module adds a settings page under the configured panel mount. Register the
// store migration with the host independently. Management requires both
// permissions. Omit this module to run solely through Go.
func (s *Service) Module(authorize func(context.Context, Permission) error) panelweb.Module {
	h := screen{service: s, authorize: authorize}
	const title = "Service keys"
	titles := map[string]string{"ru": "Сервисные ключи"}
	return panelweb.Module{
		ID: destination, Requires: []string{panelweb.SettingsID}, Pages: []string{pageName},
		Validate: func() error {
			if s == nil || authorize == nil || s.cfg.Keys.MaxTTL < day {
				return errors.New("servicekeys: screen requires authorization and at least one day of maximum lifetime")
			}
			return nil
		},
		Settings: []panelweb.Setting{{
			ID: destination, Group: panelweb.SettingProject, Title: title, Titles: titles, Order: 63,
			PanelPath: settingsPath, SettingsPage: true, Authorize: h.view,
		}},
		Routes: []panelweb.Route{
			(panelweb.Route{Method: http.MethodGet, Path: settingsPath, Page: pageName, Authorize: h.view, Handler: h.list}).
				WithNavigation(panelweb.Navigation{ID: destination, Parent: panelweb.SettingsID, Hidden: true, Title: title, Titles: titles}),
			panelweb.APIRoute(panelweb.Route{Method: http.MethodPost, Path: settingsPath, Authorize: h.manage, Handler: h.submit}),
		},
	}
}

func (h screen) view(r *web.Request) error {
	if actor, ok := panel.PrincipalFrom(r.Context()); !ok || !actor.Valid() || h.authorize == nil {
		return resource.ErrForbidden
	}
	return h.authorize(r.Context(), View)
}

func (h screen) manage(r *web.Request) error {
	if !accesscheck.AllowsMutation(r.Context()) || h.view(r) != nil || h.authorize(r.Context(), Manage) != nil {
		return resource.ErrForbidden
	}
	return nil
}

type screenData struct {
	URL              string       `json:"url"`
	Back             string       `json:"back"`
	BackLabel        string       `json:"backLabel"`
	CanManage        bool         `json:"canManage"`
	Scopes           []string     `json:"scopes"`
	MaxDays          int          `json:"maxDays"`
	Clients          []clientView `json:"clients"`
	NextURL          string       `json:"nextUrl,omitempty"`
	BackToClientsURL string       `json:"backToClientsUrl,omitempty"`
}

type clientView struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Scopes      []string  `json:"scopes"`
	Banned      bool      `json:"banned"`
	Keys        []keyView `json:"keys"`
	NextKeysURL string    `json:"nextKeysUrl,omitempty"`
}

type keyView struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Scopes     []string     `json:"scopes"`
	Generation int64        `json:"generation"`
	Revoked    bool         `json:"revoked"`
	Pending    *pendingView `json:"pending,omitempty"`
}

type pendingView struct {
	OperationID string    `json:"operationId"`
	VersionID   string    `json:"versionId"`
	Deadline    time.Time `json:"deadline"`
	Expired     bool      `json:"expired,omitempty"`
	CanConfirm  bool      `json:"canConfirm"`
}

func (h screen) list(r *web.Request) *web.Response {
	ctx := r.Context()
	back, label := panelweb.SettingsReturn(r)
	cfg := h.service.cfg.Keys
	data := screenData{
		URL: panelweb.URL(panelweb.BasePath(ctx), settingsPath), Back: back, BackLabel: label, CanManage: h.manage(r) == nil,
		MaxDays: int(cfg.MaxTTL / day), Scopes: append([]string{}, cfg.Scopes...), Clients: []clientView{},
	}
	if err := h.load(ctx, &data, r.URL.Query()); err != nil {
		return failure(err)
	}
	items, _ := panelweb.RequestSettings(r)
	return inertia.Render(pageName, inertia.Props{"serviceKeys": data, panelweb.SettingsItemsProp: items}).
		WithHeader("Cache-Control", "private, no-store")
}

func (h screen) load(ctx context.Context, data *screenData, q url.Values) error {
	var clients []keys.Client
	var err error
	if q.Get("client") != "" {
		var client keys.Client
		client, err = h.service.manager.Client(ctx, q.Get("client"))
		clients = []keys.Client{client}
	} else {
		clients, err = h.service.manager.Clients(ctx, q.Get("after"), pageSize+1)
	}
	if err != nil {
		return err
	}
	if q.Get("client") != "" || q.Get("after") != "" {
		data.BackToClientsURL = data.URL
	}
	if len(clients) == 0 {
		return nil
	}
	if len(clients) > pageSize {
		clients = clients[:pageSize]
		data.NextURL = data.URL + "?after=" + url.QueryEscape(clients[pageSize-1].ID)
	}
	pages, err := h.credentialPages(ctx, clients, q.Get("afterKey"))
	if err != nil {
		return err
	}
	var ids []string
	for _, c := range clients {
		row := clientView{ID: c.ID, Name: c.Name, Banned: c.Banned, Scopes: append([]string{}, c.Scopes...), Keys: []keyView{}}
		creds := pages[c.ID]
		if len(creds) > pageSize {
			creds = creds[:pageSize]
			row.NextKeysURL = data.URL + "?client=" + url.QueryEscape(c.ID) + "&afterKey=" + url.QueryEscape(creds[pageSize-1].ID)
		}
		for _, k := range creds {
			ids = append(ids, k.ID)
			row.Keys = append(row.Keys, keyView{
				ID: k.ID, Name: k.Name, Scopes: append([]string{}, k.Scopes...),
				Generation: k.Generation, Revoked: k.RevokedAt != nil,
			})
		}
		data.Clients = append(data.Clients, row)
	}
	pending, err := h.pendingRotations(ctx, ids)
	if err != nil {
		return err
	}
	for _, client := range data.Clients {
		for i, k := range client.Keys {
			if r, ok := pending[k.ID]; ok {
				client.Keys[i].Pending = showPending(r, h.service.store.Now())
			}
		}
	}
	return nil
}

func (h screen) credentialPages(ctx context.Context, clients []keys.Client, after string) (map[string][]keys.Credential, error) {
	// A wrapper embedding the native store may override the individual reads.
	if store, ok := h.service.store.(*keystore.Store); ok {
		ids := make([]string, len(clients))
		for i, c := range clients {
			ids[i] = c.ID
		}
		return store.CredentialsForClients(ctx, ids, after, pageSize+1)
	}
	pages := make(map[string][]keys.Credential, len(clients))
	for _, c := range clients {
		creds, err := h.service.manager.Credentials(ctx, c.ID, after, pageSize+1)
		if err != nil {
			return nil, err
		}
		pages[c.ID] = creds
	}
	return pages, nil
}

func (h screen) pendingRotations(ctx context.Context, ids []string) (map[string]keystore.Rotation, error) {
	if store, ok := h.service.store.(*keystore.Store); ok {
		return store.PendingForCredentials(ctx, ids)
	}
	pending := make(map[string]keystore.Rotation)
	for _, id := range ids {
		r, err := h.service.store.PendingForCredential(ctx, id)
		if errors.Is(err, keys.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		pending[id] = r
	}
	return pending, nil
}

func showPending(r keystore.Rotation, now time.Time) *pendingView {
	method := r.Policy.Confirmation
	deadline := r.HardDeadline
	if r.Policy.Fallback == keystore.Custom {
		deadline = r.Deadline
	}
	return &pendingView{
		OperationID: r.OperationID, VersionID: r.VersionID, Deadline: deadline,
		Expired:    !now.Before(r.HardDeadline),
		CanConfirm: (method == keystore.Operator || method == keystore.Explicit) && now.Before(deadline),
	}
}
