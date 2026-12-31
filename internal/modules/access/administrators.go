package access

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/inertia"
	"go.laravel.com/pagination"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/datagrid"
	gridlaravel "github.com/gratiflow/flint-go/datagrid/laravel"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	adminGroupID       = "flint.access.group"
	AdministratorsID   = panelweb.AdministratorsID
	AdministratorsPath = "/access/administrators"
	AdministratorsPage = "Flint/Access/Administrators"
	// AdministratorGridPage is a distinct page contract advertised by current SDKs.
	AdministratorGridPage   = "Flint/Access/AdministratorGrid"
	DirectoryPageSize       = 25
	directoryMaximumPage    = 100_000
	directorySearchFilter   = "search"
	directoryTrashFilter    = "deleted"
	directoryTrashActive    = "true"
	administratorRecordPath = AdministratorsPath + "/{administrator}"
)

// WithAdministrators adds a directory to the Access module.
func WithAdministrators() panelweb.Module {
	module := New()
	module.Pages = append(module.Pages, AdministratorsPage)
	module.Routes = append(module.Routes, panelweb.Route{
		Method: http.MethodGet, ReadOnlyView: true, Path: AdministratorsPath, Page: AdministratorsPage,
		Destination: AdministratorsID, Handler: readLegacyAdministrators,
	})
	roleDestination := &module.Navigation[0]
	roleDestination.Title, roleDestination.Titles = "Roles", map[string]string{"ru": "Роли"}
	parent := roleDestination.Parent
	roleDestination.Parent, roleDestination.Order = adminGroupID, 952
	module.Navigation = append(module.Navigation,
		panelweb.Navigation{
			ID: adminGroupID, Title: "Access", Titles: map[string]string{"ru": "Доступ"},
			Parent: parent, Order: 950, Group: true,
		},
		panelweb.Navigation{
			ID: AdministratorsID, Title: "Administrators", Titles: map[string]string{"ru": "Администраторы"},
			Path: AdministratorsPath, Parent: adminGroupID, Order: 951,
			Authorize: func(r *web.Request) error {
				ops := requestOperations(r.Context())
				if ops == nil {
					return resource.ErrForbidden
				}
				return ops.CanViewAdministrators(r.Context())
			},
		},
	)
	return module
}

// EnableAdministratorGrid selects the additive page contract for a client
// that advertises it. Existing SDKs receive the original page and complete list.
func EnableAdministratorGrid(module *panelweb.Module) {
	for i, route := range module.Routes {
		if route.Method != http.MethodGet || route.Page != AdministratorsPage || route.Destination != AdministratorsID {
			continue
		}
		module.Routes[i].Page = AdministratorGridPage
		module.Routes[i].Handler = readAdministrators
		for page, name := range module.Pages {
			if name == AdministratorsPage {
				module.Pages[page] = AdministratorGridPage
				module.Routes = append(module.Routes,
					panelweb.Route{
						Method: http.MethodDelete, Path: administratorRecordPath,
						Destination: AdministratorsID, Handler: trashAdministrator,
					},
					panelweb.Route{
						Method: http.MethodPatch, Path: administratorRecordPath + "/restore",
						Destination: AdministratorsID, Handler: restoreAdministrator,
					},
					panelweb.Route{
						Method: http.MethodPost, Path: administratorRecordPath + "/name",
						Destination: AdministratorsID, Handler: renameAdministrator,
					},
					panelweb.Route{
						Method: http.MethodPatch, Path: administratorRecordPath + "/name",
						Destination: AdministratorsID, Handler: renameAdministrator,
					},
				)
				return
			}
		}
	}
}

func readLegacyAdministrators(r *web.Request) *web.Response {
	ops := requestOperations(r.Context())
	if ops == nil {
		return web.Abort(http.StatusServiceUnavailable)
	}
	access, err := ops.ReadAccess(r.Context())
	if err != nil {
		return accessResponseError(r, err)
	}
	accounts, err := listLocalAdministratorAccounts(r.Context())
	if err != nil {
		return web.Fail(err)
	}
	return inertia.Render(AdministratorsPage, inertia.Props{"administrators": ProjectDirectory(accounts, access)})
}

// DirectoryAccount exposes only fields required by the local administrators page.
type DirectoryAccount struct {
	ID              int64  `json:"id,string"`
	Email           string `json:"email"`
	DisplayName     string `json:"displayName"`
	SecurityVersion int64  `json:"-"`
}

type directoryRole struct {
	ID    string        `json:"id"`
	Name  string        `json:"name"`
	Scope rbac.ScopeRef `json:"scope"`
}

// DirectoryRow is a local account with role assignments from the access catalogue.
type DirectoryRow struct {
	DirectoryAccount
	Member bool            `json:"member"`
	Owner  bool            `json:"owner"`
	Roles  []directoryRole `json:"roles"`
}

const adminDisplayNameField = "displayName"

func directoryField(key, en, ru string) resource.Field {
	return resource.Field{Key: key, Label: en, Labels: map[string]string{"ru": ru}, Kind: resource.Text, Read: true}
}

type adminDirectoryPerms struct {
	canTrash       bool
	canRestore     bool
	canRename      bool
	canManageTrash bool
	actorID        int64
	index          *rbac.Index
	access         rbac.Snapshot
	principal      panel.Principal
}

func resolveAdminDirectoryPerms(
	ctx context.Context, ops operations, access rbac.Snapshot, index *rbac.Index, principal panel.Principal, authenticated bool,
) adminDirectoryPerms {
	lifecycle, supported := ops.(administratorLifecycle)
	activeLocal := authenticated && supported && lifecycle.AdministratorTrashEnabled() &&
		principal.Namespace == panel.AdminNamespace && accesscheck.AllowsMutation(ctx)
	isOwnerOrManager := activeLocal && (slices.Contains(access.Superusers, principal) || index.Allows(principal, Manage))
	canTrash := isOwnerOrManager || (activeLocal && index.Allows(principal, AdministratorsDelete))
	canRestore := isOwnerOrManager || (activeLocal && index.Allows(principal, AdministratorsUpdate))
	canRename := isOwnerOrManager || (activeLocal && index.Allows(principal, AdministratorsUpdate))
	actorID, _ := strconv.ParseInt(principal.Subject, 10, 64)
	return adminDirectoryPerms{
		canTrash:       canTrash,
		canRestore:     canRestore,
		canRename:      canRename,
		canManageTrash: canTrash || canRestore,
		actorID:        actorID,
		index:          index,
		access:         access,
		principal:      principal,
	}
}

func attachAdminRowActions(
	ctx context.Context,
	viewURL string,
	projected []DirectoryRow,
	rows []panelweb.ResourceListRow,
	perms adminDirectoryPerms,
	trashed bool,
) bool {
	if !perms.canManageTrash && !perms.canRename {
		return false
	}
	var hasRenameAction bool
	for i, account := range projected {
		if account.Owner {
			continue
		}
		target := panel.Principal{Namespace: panel.AdminNamespace, Subject: rows[i].ID}
		if !actorDominatesTarget(perms.index, perms.access, perms.principal, target) {
			continue
		}
		recordURL := viewURL + "/" + rows[i].ID
		if account.ID != perms.actorID {
			switch {
			case trashed && perms.canRestore:
				rows[i].RestoreURL = panelweb.MutationURL(ctx, recordURL+"/restore")
			case !trashed && perms.canTrash:
				rows[i].DeleteURL = panelweb.MutationURL(ctx, recordURL)
			}
		}
		if !trashed && perms.canRename {
			hasRenameAction = true
			rows[i].RecordActions = append(rows[i].RecordActions, panelweb.RecordActionLink{
				RecordActionState: resource.RecordActionState{Key: "rename"},
				URL:               panelweb.MutationURL(ctx, recordURL+"/name"),
			})
		}
		rows[i].Revision = strconv.FormatInt(account.SecurityVersion, 10)
	}
	return hasRenameAction
}

func readAdministrators(r *web.Request) *web.Response {
	ops := requestOperations(r.Context())
	if ops == nil {
		return web.Abort(http.StatusServiceUnavailable)
	}
	access, err := ops.ReadAccess(r.Context())
	if err != nil {
		return accessResponseError(r, err)
	}
	ctx := r.Context()
	if err := ops.CanViewAdministrators(ctx); err != nil {
		return accessResponseError(r, err)
	}
	principal, authenticated := panel.PrincipalFrom(ctx)
	index, err := rbac.NewIndex(access)
	if err != nil {
		return accessResponseError(r, rbac.ErrUnavailable)
	}
	perms := resolveAdminDirectoryPerms(ctx, ops, access, index, principal, authenticated)
	page, search, trashed, err := directoryQuery(r.URL.RawQuery)
	if err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if trashed && !perms.canManageTrash {
		return accessResponseError(r, rbac.ErrDenied)
	}
	view, filters := buildAdminDirectoryView(r, search, trashed, perms.canManageTrash)
	pageURL := panelweb.ListPageURL(view.URL, resource.Query{Filters: filters}, 0)
	requestedPage := pagination.Page{Number: page, Size: DirectoryPageSize, URL: pageURL}
	accounts, err := pageLocalAdministratorAccounts(ctx, search, trashed, requestedPage)
	if err != nil {
		return web.Fail(err)
	}
	projected := ProjectDirectory(accounts.Items(), access)
	rows := directoryTableRows(projected, panelweb.NoticeLocale(r) == "ru")
	hasRenameAction := attachAdminRowActions(ctx, view.URL, projected, rows, perms, trashed)
	props := panelweb.ResourceListProps(r, view,
		datagrid.Page[panelweb.ResourceListRow]{
			Rows: rows, Page: accounts.CurrentPage(), PageSize: accounts.PerPage(), Total: accounts.Total(),
		}, filters,
	)
	if hasRenameAction {
		props["recordActions"] = adminRenameRecordActions()
	}
	if accounts.LastPage() > directoryMaximumPage {
		// Cap navigation, without changing the advertised record count.
		accounts = pagination.New(accounts.Items(), directoryMaximumPage*DirectoryPageSize, requestedPage)
	}
	attachAdminInviteTitleAction(r, ops, trashed, props)
	navigation := gridlaravel.CountedNavigation(accounts)
	props["gridPager"] = panelweb.ResourcePager(navigation, datagrid.PreviousNext)
	// The rows contain server-localized labels. Keep the bounded page and
	// pagination metadata together when Inertia reloads just the locale.
	for _, key := range []string{"rows", "page", "pageSize", "total", "filters", "gridPager"} {
		props[key] = inertia.Always(props[key])
	}
	return inertia.Render(AdministratorGridPage, props)
}

func buildAdminDirectoryView(
	r *web.Request, search string, trashed, canManageTrash bool,
) (panelweb.ResourcePage, map[string]string) {
	fields := []resource.Field{
		directoryField(adminDisplayNameField, "Display name", "Имя"),
		directoryField("email", "Email", "Почта"),
		directoryField("membership", "Access", "Доступ"),
		directoryField("roles", "Roles", "Роли"),
		directoryField("id", "ID", "ID"),
		directoryField("identity", "Identity", "Идентификатор"),
	}
	filters := map[string]string{}
	if search != "" {
		filters[directorySearchFilter] = search
	}
	view := panelweb.ResourcePage{
		Descriptor: resource.Descriptor{
			Key: AdministratorsID, Title: "Administrators", Titles: map[string]string{"ru": "Администраторы"},
			Fields: fields, SoftDelete: canManageTrash, Versioned: canManageTrash, Filters: []resource.Filter{{
				Key: directorySearchFilter, Label: "Email or name", Labels: map[string]string{"ru": "Почта или имя"}, Kind: resource.Text,
			}},
		},
		URL: panelweb.URL(panelweb.BasePath(r.Context()), AdministratorsPath),
	}
	if canManageTrash {
		view.Filters = append(view.Filters, resource.Filter{
			Key: directoryTrashFilter, Label: "Deleted", Labels: map[string]string{"ru": "Удалённые"}, Kind: resource.Toggle,
		})
	}
	if trashed {
		filters[directoryTrashFilter] = directoryTrashActive
	}
	return view, filters
}

func adminRenameRecordActions() []resource.RecordActionInfo {
	return []resource.RecordActionInfo{{
		Key:    "rename",
		Label:  "Rename",
		Labels: map[string]string{"ru": "Переименовать"},
		Form: &resource.ActionForm{
			Fields: []resource.Field{{
				Key: adminDisplayNameField, Label: "Display name", Labels: map[string]string{"ru": "Имя"},
				Kind: resource.Text, Create: true, Update: true, Required: true,
			}},
		},
	}}
}

func attachAdminInviteTitleAction(r *web.Request, ops operations, trashed bool, props inertia.Props) {
	issuer, ok := ops.(interface {
		AdministratorInvitationLink(r *web.Request) (string, bool)
	})
	if !ok || trashed {
		return
	}
	link, show := issuer.AdministratorInvitationLink(r)
	if !show {
		return
	}
	action := resource.ListTitleAction{
		URL: link, Label: "Invite administrator", Labels: map[string]string{"ru": "Пригласить администратора"},
	}
	if link == "" {
		action.Label = "Administrator invitations are disabled. Enable invitations and configure an authentication mail sender."
		action.Labels["ru"] = "Приглашения отключены. Включите приглашения и настройте отправку почты."
	}
	props["titleAction"] = action
}

func directoryQuery(raw string) (int, string, bool, error) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return 0, "", false, resource.ErrInvalidQuery
	}
	for key := range query {
		if strings.HasPrefix(key, "filter.") && key != "filter."+directorySearchFilter && key != "filter."+directoryTrashFilter {
			return 0, "", false, resource.ErrInvalidQuery
		}
	}
	page := 1
	if pages, exists := query["page"]; exists {
		if len(pages) != 1 {
			return 0, "", false, resource.ErrInvalidQuery
		}
		page, err = strconv.Atoi(pages[0])
		if err != nil || page < 1 || page > directoryMaximumPage {
			return 0, "", false, resource.ErrInvalidQuery
		}
	}
	search := strings.TrimSpace(query.Get("filter." + directorySearchFilter))
	if len(search) > 254 || len(query["filter."+directorySearchFilter]) > 1 {
		return 0, "", false, resource.ErrInvalidQuery
	}
	trashed := false
	if flags, present := query["filter."+directoryTrashFilter]; present {
		if len(flags) != 1 || flags[0] != "" && flags[0] != directoryTrashActive && flags[0] != "false" {
			return 0, "", false, resource.ErrInvalidQuery
		}
		trashed = flags[0] == directoryTrashActive
	}
	return page, search, trashed, nil
}

func directoryTableRows(projected []DirectoryRow, russian bool) []panelweb.ResourceListRow {
	owner, member, unassigned := "Owner", "RBAC member", "No RBAC membership"
	global, noRoles := "Entire panel", "No role assignments."
	if russian {
		owner, member, unassigned, global, noRoles = "Владелец", "Участник RBAC", "Нет доступа RBAC", "Вся панель", "Роли не назначены."
	}
	out := make([]panelweb.ResourceListRow, 0, len(projected))
	for _, account := range projected {
		membership := unassigned
		switch {
		case account.Owner:
			membership = owner
		case account.Member:
			membership = member
		}
		roles := make([]string, 0, len(account.Roles))
		for _, role := range account.Roles {
			scope := global
			if role.Scope.Kind != "" {
				scope = role.Scope.Kind + "/" + role.Scope.ID
			}
			name := role.Name
			if name == "" {
				name = role.ID
			}
			roles = append(roles, name+" · "+scope)
		}
		roleText := noRoles
		if len(roles) > 0 {
			roleText = strings.Join(roles, "; ")
		}
		id := strconv.FormatInt(account.ID, 10)
		out = append(out, panelweb.ResourceListRow{ID: id, Values: map[string]any{
			"id": id, "identity": panel.AdminNamespace + "/" + id, "email": account.Email,
			"displayName": account.DisplayName, "membership": membership, "roles": roleText,
		}})
	}
	return out
}

// ProjectDirectory matches role assignments by the exact local administrator identity.
func ProjectDirectory(accounts []DirectoryAccount, access rbac.Snapshot) []DirectoryRow {
	members := make(map[panel.Principal]bool, len(access.Members))
	owners := make(map[panel.Principal]bool, len(access.Superusers))
	names := make(map[string]string, len(access.Roles))
	roles := make(map[panel.Principal][]directoryRole)
	for _, member := range access.Members {
		members[member] = true
	}
	for _, owner := range access.Superusers {
		owners[owner] = true
	}
	for _, role := range access.Roles {
		names[role.ID] = role.Name
	}
	for _, assignment := range access.Assignments {
		if assignment.Principal.Namespace == panel.AdminNamespace {
			roles[assignment.Principal] = append(roles[assignment.Principal], directoryRole{
				ID: assignment.RoleID, Name: names[assignment.RoleID], Scope: assignment.Scope,
			})
		}
	}
	rows := make([]DirectoryRow, 0, len(accounts))
	for _, account := range accounts {
		identity := panel.Principal{Namespace: panel.AdminNamespace, Subject: strconv.FormatInt(account.ID, 10)}
		rows = append(rows, DirectoryRow{
			DirectoryAccount: account, Member: members[identity], Owner: owners[identity], Roles: roles[identity],
		})
	}
	return rows
}

func actorDominatesTarget(index *rbac.Index, snapshot rbac.Snapshot, actor, target panel.Principal) bool {
	if index.Superuser(actor) || index.Allows(actor, Manage) {
		return true
	}
	rolePerms := make(map[string][]string, len(snapshot.Roles))
	for _, role := range snapshot.Roles {
		rolePerms[role.ID] = role.Permissions
	}
	for _, assignment := range snapshot.Assignments {
		if assignment.Principal != target {
			continue
		}
		for _, perm := range rolePerms[assignment.RoleID] {
			if !index.Allows(actor, perm) {
				return false
			}
		}
	}
	return true
}
