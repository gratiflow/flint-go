// Package api publishes explicit, independently authorized projections of Flint
// resources on Laravel's stateless router. It does not install a panel.
package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"

	audit "github.com/assurrussa/laravel-go-audit"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/modules/crud"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// Operation identifies one capability in a publication.
type Operation string

// ServiceNamespace identifies machine principals issued by api/servicekeys.
const ServiceNamespace = "flint-service"

// Built-in operations use the model's existing scoped, transactional handlers.
const (
	List   Operation = "list"
	Detail Operation = "detail"
	Create Operation = "create"
	Update Operation = "update"
	Delete Operation = "delete"
)

// Config selects the model catalog, routes and optional live policy source.
// Resources and Patches accept flint.Registration and flint.ResourcePatch.
type Config struct {
	Resources      []panelweb.Registration
	Patches        []panelweb.ResourcePatch
	UploadProfiles map[string]resource.Upload
	Publications   []Publication
	// Journal enables the host's audit journal for reads and writes on
	// resources that declare history. External history uses its own source.
	Journal *audit.Journal
	// Jobs is optional. Synchronous endpoints need no queue or worker.
	Jobs     *Jobs
	Settings func(context.Context, string) (*Restrictions, error)
	// Grant supplies the immutable ceiling enrolled for this credential when
	// the publication's live settings require one.
	Grant func(ctx context.Context, name string, identity Identity) (*Restrictions, error)
}

// Publication exposes only named operations. Path is relative to Laravel's
// APIPrefix. Nil field lists omit their routes. A non-nil list must have fields.
type Publication struct {
	Name     string
	Resource string
	Path     string
	List     []string
	Detail   []string
	Create   []string
	Update   []string
	Delete   bool
	Filters  []string
	Sorts    []string
	PageSize int
	Guest    []Operation
	// Endpoints explicitly enable additional resource operations.
	Endpoints []Endpoint
	// GuestID resolves a trusted, stable visitor identity for private
	// previews and jobs. A client-supplied identifier is insufficient.
	GuestID func(*web.Request) (string, error)
	// HasCredentials recognizes additional credential sources on guest routes.
	// Report presence even for malformed or empty values. Authorization always
	// selects Authenticate, regardless of this callback's result.
	HasCredentials func(*web.Request) bool
	Authenticate   func(*web.Request) (Identity, error)
	// BindAccess optionally attaches authoritative resource permissions for
	// a verified caller, for example panel.BindResourceAccess.
	BindAccess func(context.Context) (context.Context, error)
	// Decide can supply additional restrictions for this publication, including
	// a bounded cache of a complete decision. Guests have a zero Identity.
	Decide func(ctx context.Context, operation Operation, caller Identity) ([]*Restrictions, error)
	// Authorize also runs for allowed guests. Current reports false for them.
	Authorize func(context.Context, Operation) error
	// Respond formats a successful, already projected response.
	Respond func(context.Context, Operation, int, any) *web.Response
}

// Identity is returned by a trusted verifier. Principal identifies the owner
// in its own namespace. Scopes are interpreted by the application's Authorize.
type Identity struct {
	CredentialID string
	// ApplicationID is set by a delegated verifier. The principal remains
	// the resource owner, and the application has its own narrower scopes.
	ApplicationID string
	Principal     panel.Principal
	Scopes        []string
	Restrictions  *Restrictions
	// AfterSuccess runs for an authorized operation with a buffered 2xx
	// response, including the built-in 204. Replacements and streams do
	// not qualify. It cannot change the result of a committed write.
	AfterSuccess func(context.Context) `json:"-"`
}

// Restrictions can only narrow a publication. A nil slice inherits the Go
// ceiling. A present empty slice denies all entries, including the last field.
type Restrictions struct {
	RequireGrant bool                   `json:"requireGrant,omitempty"`
	Disabled     bool                   `json:"disabled"`
	Operations   []Operation            `json:"operations"`
	Guest        []Operation            `json:"guest"`
	Fields       map[Operation][]string `json:"fields"`
	Filters      []string               `json:"filters"`
	Sorts        []string               `json:"sorts"`
	PageSize     int                    `json:"pageSize"`
}

// Server is an immutable Laravel package. Register it in laravel.Options.Packages.
type Server struct {
	routes []endpoint
	jobs   *Jobs
}

type endpoint struct {
	jobs          *Jobs
	ext           Endpoint
	journal       *audit.Journal
	operation     Operation
	method        string
	path          string
	publication   Publication
	declaredGuest []Operation
	model         laravelmodel.Compiled
	plan          laravelmodel.ReadPlan
	settings      func(context.Context, string) (*Restrictions, error)
	grant         func(context.Context, string, Identity) (*Restrictions, error)
}

var routePath = regexp.MustCompile(`^(/[a-zA-Z0-9_-]+)+$`)

// New compiles model declarations and rejects ambiguous or invalid routes at startup.
func New(cfg Config) (*Server, error) {
	models, err := crud.CompileCatalog(cfg.Resources, cfg.Patches, cfg.UploadProfiles)
	if err != nil {
		return nil, err
	}
	s := &Server{}
	if cfg.Jobs != nil {
		jobs, err := cfg.Jobs.prepare()
		if err != nil {
			return nil, err
		}
		s.jobs = jobs
	}
	names, paths := map[string]bool{}, map[string]bool{}
	for _, p := range cfg.Publications {
		if len(p.Name) > 64 || !identifier.Module.MatchString(p.Name) || names[p.Name] ||
			!routePath.MatchString(p.Path) || paths[p.Path] {
			return nil, fmt.Errorf("api: invalid or duplicate publication %q at %q", p.Name, p.Path)
		}
		names[p.Name], paths[p.Path] = true, true
		model, ok := models[p.Resource]
		if !ok {
			return nil, fmt.Errorf("api: unknown resource %q", p.Resource)
		}
		if err := s.add(cfg, model, clone(p)); err != nil {
			return nil, fmt.Errorf("api: publication %q: %w", p.Name, err)
		}
	}
	if err := s.checkEndpointPaths(); err != nil {
		return nil, err
	}
	return s, nil
}

func clone(p Publication) Publication {
	p.Endpoints = slices.Clone(p.Endpoints)
	for i := range p.Endpoints {
		p.Endpoints[i].Fields = slices.Clone(p.Endpoints[i].Fields)
	}
	p.List, p.Detail = slices.Clone(p.List), slices.Clone(p.Detail)
	p.Create, p.Update = slices.Clone(p.Create), slices.Clone(p.Update)
	p.Filters, p.Sorts = slices.Clone(p.Filters), slices.Clone(p.Sorts)
	p.Guest = slices.Clone(p.Guest)
	return p
}

func (p Publication) spec() laravelmodel.ReadSpec {
	return laravelmodel.ReadSpec{
		Key: p.Resource, List: p.List, Detail: p.Detail, Filters: p.Filters, Sorts: p.Sorts, PageSize: p.PageSize,
	}
}

func (s *Server) add(cfg Config, m laravelmodel.Compiled, p Publication) error {
	if err := validateWrites(m.Definition(), p); err != nil {
		return err
	}
	paged := slices.ContainsFunc(p.Endpoints, Endpoint.Paged)
	if p.List == nil && (p.Sorts != nil || p.Filters != nil || p.PageSize != 0 && !paged) {
		return errors.New("query options require list fields")
	}
	var plan laravelmodel.ReadPlan
	if p.List != nil || p.Detail != nil {
		spec := p.spec()
		if p.List == nil {
			spec.PageSize = 0
		}
		read, err := laravelmodel.CompileAPIRead(m, spec)
		if err != nil {
			return err
		}
		plan = read
		if p.List != nil {
			p.PageSize = plan.Catalog().PageSize
		}
	}
	if err := normalizeLimit(&p); err != nil {
		return err
	}
	base := endpoint{
		model: m, plan: plan, publication: p, declaredGuest: p.Guest,
		settings: cfg.Settings, grant: cfg.Grant, journal: cfg.Journal, jobs: s.jobs,
	}
	var operations []Operation
	for _, route := range []struct {
		op      Operation
		method  string
		path    string
		enabled bool
	}{
		{List, http.MethodGet, p.Path, p.List != nil},
		{Detail, http.MethodGet, p.Path + "/{id}", p.Detail != nil},
		{Create, http.MethodPost, p.Path, p.Create != nil},
		{Update, http.MethodPatch, p.Path + "/{id}", p.Update != nil},
		{Delete, http.MethodDelete, p.Path + "/{id}", p.Delete},
	} {
		if !route.enabled {
			continue
		}
		if !slices.Contains(p.Guest, route.op) && (p.Authenticate == nil || p.Authorize == nil) {
			return fmt.Errorf("%s requires authentication and authorization", route.op)
		}
		operations = append(operations, route.op)
		base.operation, base.method, base.path = route.op, route.method, route.path
		s.routes = append(s.routes, base)
	}
	for _, extra := range p.Endpoints {
		route, err := base.extended(extra)
		if err != nil {
			return err
		}
		if slices.Contains(operations, route.operation) {
			return fmt.Errorf("duplicate operation %q", route.operation)
		}
		operations = append(operations, route.operation)
		s.routes = append(s.routes, route)
	}
	if len(operations) == 0 {
		return errors.New("no operations")
	}
	for _, op := range p.Guest {
		if !slices.Contains(operations, op) {
			return fmt.Errorf("unknown guest operation %q", op)
		}
	}
	return nil
}

func validateWrites(d resource.Descriptor, p Publication) error {
	if (p.Update != nil || p.Delete) && !d.Versioned {
		return errors.New("update and delete require a revision column")
	}
	if d.Snapshot && (p.Update != nil || p.Delete) {
		return errors.New("snapshot writes require a dedicated handler")
	}
	for op, keys := range map[Operation][]string{Create: p.Create, Update: p.Update} {
		if keys != nil && len(keys) == 0 {
			return fmt.Errorf("%s requires fields", op)
		}
		for i, k := range keys {
			allowed := slices.ContainsFunc(d.Fields, func(f resource.Field) bool {
				return f.Key == k && f.Upload == nil && f.Gallery == nil && f.ActionFile == nil &&
					f.Kind != resource.Gallery && f.Kind != resource.ActionFile &&
					((op == Create && f.Create) || (op == Update && f.Update))
			})
			if !allowed || slices.Contains(keys[:i], k) {
				return fmt.Errorf("invalid %s field %q", op, k)
			}
		}
	}
	return nil
}

// Register mounts the declared routes and observes successful operations.
func (s *Server) Register(app *laravel.Registrar) error {
	if len(s.routes) == 0 {
		return nil
	}
	if err := s.validateFileDisks(app.Config()); err != nil {
		return err
	}
	if err := s.registerJobs(app); err != nil {
		return err
	}
	app.Middleware(ObserveResponses)
	app.API(func(router *routing.Router, _ *config.Config) {
		for _, route := range s.routes {
			registered := router.Match([]string{route.method}, route.path, route.serve)
			if route.operation == FileUpload {
				registered.Middleware(web.MiddlewareFunc(route.limitFileUpload))
			}
			if route.operation == ImportPreview || route.operation == ImportApply {
				registered.Middleware(web.MiddlewareFunc(route.limitTransfer))
			}
		}
	})
	return nil
}
