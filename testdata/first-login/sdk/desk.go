package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"app/models"

	"go.laravel.com/auth"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
)

// Each browser has a fresh server. The two handlers operate on the same document.
type desk struct {
	mu sync.Mutex
	title string
	writes int
	downloaded chan struct{}
}

func (d *desk) document(r *web.Request) map[string]any {
	action := map[string]string{"url": "/site/documents/17", "method": http.MethodPatch}
	if d.writes == 0 {
		action = map[string]string{"url": flint.PanelMutationURL(r, "/desk/title"), "method": http.MethodPost}
	}
	return map[string]any{"title": d.title, "writes": d.writes, "action": action}
}

func (d *desk) panel(cfg flint.Config, modules []flint.Module) *flint.Panel {
	mode := "host"
	if os.Getenv("DESK_INDEPENDENT") == "1" {
		mode = "independent"
		cfg.LoginURL, cfg.Authorize = "", nil
		modules = flint.Shell(adminauth.Module())
	}
	d.title = "Field notes"
	d.downloaded = make(chan struct{}, 1)
	page := flint.Page(flint.PageOptions{
		ID: "desk", Title: "Document desk", Component: "Desk", Path: "/desk",
		Load: func(r *web.Request) (any, error) {
			d.mu.Lock()
			defer d.mu.Unlock()
			props := map[string]any{
				"record": d.document(r),
				"stream": flint.PanelURL(r, "/desk/progress"),
				"file": flint.PanelURL(r, "/desk/file"),
				"public": "/site/public", "user": "/site/user", "group": "/site/team/user",
				"forward": "/site/forward", "logout": "/site/logout",
			}
			if cfg.BasePath == "/" {
				props["reports"] = map[string]string{"number": "/reports/7", "fixed": "/reports/42", "draft": "/reports/draft"}
			}
			return props, nil
		},
		API: []flint.Route{
			{Method: http.MethodPost, Path: "/desk/title", Handler: d.save},
			{Method: http.MethodGet, Path: "/desk/progress", Handler: d.stream},
			{Method: http.MethodGet, Path: "/desk/file", Handler: d.download},
		},
	})
	station := string(cfg.Client) + ":" + cfg.BasePath + ":" + mode
	if cfg.BasePath != "/" {
		modules = append(modules, flint.Workspace())
	}
	// The two clients share an account, so keep personal grid preferences separate.
	list := orders("desk-orders-" + string(cfg.Client), station, cfg.BasePath == "/")
	return flint.New(cfg, append(modules, page, orderDesk(), flint.CRUD(assignments(station), list, tickets(station)))...)
}

func (d *desk) routes(router *routing.Router, panel *flint.Panel) {
	if panel.URL("/") == "/" {
		reportRoutes(router, panel)
	}
	router.Get("/site/public", siteIdentity).Middleware(panel.FetchRoutes())
	router.Post("/site/public", siteIdentity) // The GET registration must not opt in POST.
	router.Get("/site/forward", func(r *web.Request) *web.Response {
		return web.Redirect("/site/next")
	}).Middleware(panel.FetchRoutes())
	router.Get("/site/next", siteIdentity)
	router.Get("/site/user", siteIdentity).Middleware(panel.FetchRoutes(flint.WithSiteSession()))
	router.Middleware(panel.FetchRoutes(flint.WithSiteSession())).Group(func(site *routing.Router) {
		site.Prefix("/site/team").Group(func(team *routing.Router) {
			team.Get("/user", siteIdentity)
		})
		site.Patch("/site/documents/17", func(r *web.Request) *web.Response {
			user := auth.User[models.User](r)
			if user == nil || !user.IsStaff || r.Header.Get("X-Flint-Session-Binding") != "" || r.Header.Get("X-CSRF-TOKEN") != "" {
				return web.Abort(http.StatusForbidden)
			}
			return d.save(r)
		})
		site.Post("/site/logout", func(r *web.Request) *web.Response {
			if err := auth.Logout(r); err != nil {
				return web.Fail(err)
			}
			return web.NoContent()
		})
	})
}

// Only the numeric GET opts in. Laravel selects the static sibling or the
// fallback for other paths, even when a template alone would accept them.
func reportRoutes(router *routing.Router, panel *flint.Panel) {
	var allowed, foreign atomic.Int64
	other := func(r *web.Request) *web.Response {
		foreign.Add(1)
		return web.Text("ordinary site")
	}
	router.Get("/reports/{id}", func(r *web.Request) *web.Response {
		allowed.Add(1)
		return web.Text(r.PathValue("id"))
	}).Where("id", routing.Number).Middleware(panel.FetchRoutes())
	router.Get("/reports/42", other)
	router.Post("/reports/7", other)
	router.Prefix("/reports").Fallback(other)
	router.Get("/site/report-counts", func(r *web.Request) *web.Response {
		return web.JSON(map[string]int64{"allowed": allowed.Load(), "foreign": foreign.Load()})
	})
}

func siteIdentity(r *web.Request) *web.Response {
	id := auth.ID(r)
	if id == "" && r.URL.Path != "/site/public" {
		return web.Text("signed out").WithStatus(http.StatusUnauthorized)
	}
	// Observe the incoming cookie path overlap before Laravel's decryption filter.
	_, panelCookieErr := r.Request.Cookie("flint_admin_session")
	return web.JSON(map[string]any{
		"id": id, "cookies": r.Header.Get("Cookie") != "",
		"panelCookie": panelCookieErr == nil,
		"binding": r.Header.Get("X-Flint-Session-Binding") != "", "csrf": r.Header.Get("X-CSRF-TOKEN") != "",
	}).WithHeader("Cache-Control", "no-store")
}

func (d *desk) save(r *web.Request) *web.Response {
	if r.Header.Get("X-Desk-Action") != "rename" {
		return web.Abort(http.StatusBadRequest)
	}
	title := r.FormValue("title")
	if title == "Conflict" {
		return web.Text("Title taken").WithStatus(http.StatusConflict)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.title, d.writes = title, d.writes+1
	return web.JSON(d.document(r))
}

func (d *desk) stream(r *web.Request) *web.Response {
	return web.Stream(func(w io.Writer) error {
		if _, err := io.WriteString(w, "started\n"); err != nil {
			return err
		}
		// The client requests the file only after reading the first line.
		select {
		case <-d.downloaded:
			_, err := io.WriteString(w, "finished\n")
			return err
		case <-r.Context().Done():
			return r.Context().Err()
		case <-time.After(10 * time.Second):
			return fmt.Errorf("download did not start while the progress stream was open")
		}
	})
}

func (d *desk) download(r *web.Request) *web.Response {
	p, ok := flint.PrincipalFrom(r)
	if !ok {
		return web.Abort(http.StatusForbidden)
	}
	select {
	case d.downloaded <- struct{}{}:
	default:
	}
	return web.StreamDownload("notes.txt", func(w io.Writer) error {
		_, err := io.WriteString(w, "Draft attachment")
		return err
	}).WithHeader("X-Desk-Account", p.Namespace)
}
