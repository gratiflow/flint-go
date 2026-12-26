package flint

import (
	"context"
	"maps"
	"slices"
	"time"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/access"
	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/inbox"
	"github.com/gratiflow/flint-go/inspector"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/monitor"
	"github.com/gratiflow/flint-go/operations"
)

const (
	// InspectorView permits viewing page and table timing metrics in SQL Inspector.
	InspectorView = "flint.inspector.view"
	// InspectorDebug permits viewing raw SQL queries in SQL Inspector (including production).
	InspectorDebug = "flint.inspector.debug"

	monitoringGroupID = "flint.monitoring"
)

type sqlInspectorFeature struct {
	config inspector.Config
}

type hostAppearanceFeature struct{}

// SQLInspectorOption customizes [WithSQLInspector].
type SQLInspectorOption func(*inspector.Config)

// SQLInspectorSlowThreshold sets the slow query highlight threshold (defaults to 100ms).
func SQLInspectorSlowThreshold(d time.Duration) SQLInspectorOption {
	return func(cfg *inspector.Config) {
		if cfg.Default == nil {
			cfg.Default = &inspector.Settings{Mode: inspector.Debug}
		}
		cfg.Default.Slow = d
	}
}

// SQLInspectorDevelopment marks the environment as development (enabling Debug without ProductionDebug).
func SQLInspectorDevelopment(dev bool) SQLInspectorOption {
	return func(cfg *inspector.Config) { cfg.Development = dev }
}

// SQLInspectorAuthorize replaces the default RBAC policy (flint.inspector.view / flint.inspector.debug).
func SQLInspectorAuthorize(authorize func(*web.Request, inspector.Scope) inspector.Access) SQLInspectorOption {
	return func(cfg *inspector.Config) { cfg.Authorize = authorize }
}

// SQLInspectorModule creates a standalone opt-in SQL Inspector module that registers
// standard permissions (flint.inspector.view, flint.inspector.debug) and binds the
// panel's Inspector automatically. Call panel.Run(options) or panel.InstallOptions(&options)
// to attach the SQL QueryListener to Laravel.
func SQLInspectorModule(opts ...SQLInspectorOption) Module {
	cfg := inspector.Config{
		Enabled:              true,
		AllowProductionDebug: true,
		Authorize: func(r *web.Request, _ inspector.Scope) inspector.Access {
			if !Can(r, InspectorView) && !Can(r, InspectorDebug) {
				return inspector.Access{}
			}
			if Can(r, InspectorDebug) {
				return inspector.Access{Max: inspector.Debug, ProductionDebug: true}
			}
			return inspector.Access{Max: inspector.Detailed}
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	module := Module{
		ID:          "flint.sql-inspector",
		Permissions: []string{InspectorView, InspectorDebug},
	}
	panelweb.SetModuleFeature(&module, sqlInspectorFeature{config: cfg})
	return module
}

type presetConfig struct {
	independentAuth    *adminauth.Config
	accessConfig       *access.Config
	appearanceAuth     func(context.Context, Principal) error
	localeOptions      []LocaleOptions
	workspaceOptions   []WorkspaceOptions
	inboxOptions       []inbox.Options
	operationsConfig   *operations.Config
	queueOptions       *monitor.QueueOptions
	workflowConfig     *monitor.WorkflowConfig
	sqlInspectorOpts   []SQLInspectorOption
	enableSQLInspector bool
	extraModules       []Module

	withoutCRUD            bool
	withoutSettings        bool
	withoutPersonalTheme   bool
	withoutLocale          bool
	withoutWorkspace       bool
	withoutAppearance      bool
	withoutVersion         bool
	withoutInbox           bool
	withoutRolePreview     bool
	withoutOperations      bool
	withoutQueueMonitor    bool
	withoutWorkflowMonitor bool
	withoutInvitations     bool
	withoutStarterRoles    bool
}

// PresetOption customizes [BaseModules] and [FullModules].
type PresetOption func(*presetConfig)

// WithIndependentAuth enables Flint's independent administrator accounts,
// MFAOptional (unless explicitly overridden), built-in Access with Administrators
// directory, and RolePreview.
func WithIndependentAuth(cfg ...adminauth.Config) PresetOption {
	return func(p *presetConfig) {
		var c adminauth.Config
		if len(cfg) > 0 {
			c = cfg[0]
		}
		if c.Security.MFA == "" {
			c.Security.MFA = adminauth.MFAOptional
		}
		p.independentAuth = &c
	}
}

// WithAccess configures the built-in RBAC module explicitly inside a preset.
func WithAccess(cfg access.Config) PresetOption {
	return func(p *presetConfig) {
		copied := cfg
		p.accessConfig = &copied
	}
}

// WithAppearancePolicy supplies an explicit authorization callback for ProjectAppearance.
func WithAppearancePolicy(authorize func(context.Context, Principal) error) PresetOption {
	return func(p *presetConfig) { p.appearanceAuth = authorize }
}

// WithLocale customizes the installed Locale module inside a preset.
func WithLocale(opts ...LocaleOptions) PresetOption {
	return func(p *presetConfig) { p.localeOptions = slices.Clone(opts) }
}

// WithWorkspace customizes the installed Workspace module inside a preset.
func WithWorkspace(opts ...WorkspaceOptions) PresetOption {
	return func(p *presetConfig) { p.workspaceOptions = slices.Clone(opts) }
}

// WithInbox customizes the installed Inbox module inside a preset.
func WithInbox(opts ...inbox.Options) PresetOption {
	return func(p *presetConfig) { p.inboxOptions = slices.Clone(opts) }
}

// WithOperationsConfig customizes the operations.Module configuration inside FullModules.
func WithOperationsConfig(cfg operations.Config) PresetOption {
	return func(p *presetConfig) {
		copied := cfg
		p.operationsConfig = &copied
	}
}

// WithQueueMonitor customizes monitor.Queues targets and external sources inside FullModules.
func WithQueueMonitor(opts monitor.QueueOptions) PresetOption {
	return func(p *presetConfig) {
		copied := opts
		p.queueOptions = &copied
	}
}

// WithWorkflowMonitor customizes monitor.Workflows scenarios inside FullModules.
func WithWorkflowMonitor(cfg monitor.WorkflowConfig) PresetOption {
	return func(p *presetConfig) {
		copied := cfg
		p.workflowConfig = &copied
	}
}

// WithSQLInspector enables the built-in SQL Inspector with flint.inspector.view
// and flint.inspector.debug permissions.
func WithSQLInspector(opts ...SQLInspectorOption) PresetOption {
	return func(p *presetConfig) {
		p.enableSQLInspector = true
		p.sqlInspectorOpts = append(p.sqlInspectorOpts, opts...)
	}
}

// WithModules appends application-specific modules to a preset.
func WithModules(modules ...Module) PresetOption {
	return func(p *presetConfig) { p.extraModules = append(p.extraModules, modules...) }
}

// WithoutCRUD omits the model CRUD module from the preset.
func WithoutCRUD() PresetOption { return func(p *presetConfig) { p.withoutCRUD = true } }

// WithoutSettings omits the Settings hub from the preset.
func WithoutSettings() PresetOption { return func(p *presetConfig) { p.withoutSettings = true } }

// WithoutPersonalTheme omits per-account theme persistence from the preset.
func WithoutPersonalTheme() PresetOption {
	return func(p *presetConfig) { p.withoutPersonalTheme = true }
}

// WithoutLocale omits the language switcher from the preset.
func WithoutLocale() PresetOption { return func(p *presetConfig) { p.withoutLocale = true } }

// WithoutWorkspace omits personal workspace views and display preferences from the preset.
func WithoutWorkspace() PresetOption { return func(p *presetConfig) { p.withoutWorkspace = true } }

// WithoutAppearance omits shared ProjectAppearance branding settings from the preset.
func WithoutAppearance() PresetOption { return func(p *presetConfig) { p.withoutAppearance = true } }

// WithoutVersion omits the Flint version info section from the preset.
func WithoutVersion() PresetOption { return func(p *presetConfig) { p.withoutVersion = true } }

// WithoutInbox omits the personal notification center from the preset.
func WithoutInbox() PresetOption { return func(p *presetConfig) { p.withoutInbox = true } }

// WithoutRolePreview omits read-only role preview from the preset.
func WithoutRolePreview() PresetOption { return func(p *presetConfig) { p.withoutRolePreview = true } }

// WithoutOperations omits background operations (import/export center) from FullModules.
func WithoutOperations() PresetOption { return func(p *presetConfig) { p.withoutOperations = true } }

// WithoutQueueMonitor omits queue monitoring from FullModules.
func WithoutQueueMonitor() PresetOption {
	return func(p *presetConfig) { p.withoutQueueMonitor = true }
}

// WithoutWorkflowMonitor omits workflow monitoring from FullModules.
func WithoutWorkflowMonitor() PresetOption {
	return func(p *presetConfig) { p.withoutWorkflowMonitor = true }
}

// WithoutInvitations disables automatic administrator invitations in FullModules.
func WithoutInvitations() PresetOption { return func(p *presetConfig) { p.withoutInvitations = true } }

// WithoutStarterRoles disables seeding initial starter roles (administrator, editor, viewer)
// on bootstrap in BaseModules and FullModules.
func WithoutStarterRoles() PresetOption {
	return func(p *presetConfig) { p.withoutStarterRoles = true }
}

// BaseModules builds a ready-to-use panel that runs immediately after database
// migrations without requiring an outbound mail provider or queue worker:
// Shell, CRUD, Settings, PersonalTheme, Locale, Workspace, ProjectAppearance,
// Version and Inbox. When WithIndependentAuth is supplied, it also installs
// adminauth (defaulting to MFAOptional), Access with Administrators directory,
// and RolePreview.
func BaseModules(opts ...PresetOption) []Module {
	var cfg presetConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return buildPresetModules(cfg, false)
}

// FullModules extends BaseModules with the operational background suite:
// Access, administrator invitations (when independent auth + mail are configured),
// operations.Module, monitor.Queues and monitor.Workflows (pre-populated with
// monitor.AdminInvitationScenario() under a shared Monitoring navigation group).
func FullModules(opts ...PresetOption) []Module {
	var cfg presetConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return buildPresetModules(cfg, true)
}

func buildPresetModules(cfg presetConfig, full bool) []Module {
	modules := []Module{Dashboard(), Sidebar(), Breadcrumbs(), Search()}
	if !cfg.withoutCRUD {
		modules = append(modules, CRUD())
	}
	if !cfg.withoutSettings {
		modules = append(modules, Settings())
	}
	if !cfg.withoutPersonalTheme {
		modules = append(modules, PersonalTheme())
	}
	if !cfg.withoutLocale {
		modules = append(modules, Locale(cfg.localeOptions...))
	}
	if !cfg.withoutWorkspace {
		modules = append(modules, Workspace(cfg.workspaceOptions...))
	}
	if !cfg.withoutVersion {
		modules = append(modules, Version())
	}
	if !cfg.withoutInbox {
		modules = append(modules, inbox.Module(cfg.inboxOptions...))
	}

	hasAccess := cfg.accessConfig != nil || cfg.independentAuth != nil || full
	if cfg.independentAuth != nil {
		authCfg := *cfg.independentAuth
		if full && !cfg.withoutInvitations && authCfg.Security.Mail != nil {
			authCfg.Invitations = true
		}
		modules = append(modules, adminauth.Module(authCfg))
	}
	if hasAccess {
		modules = appendPresetAccessModules(modules, cfg)
	}

	if !cfg.withoutAppearance {
		appearanceMod := ProjectAppearance(cfg.appearanceAuth)
		if !hasAccess && cfg.appearanceAuth == nil {
			panelweb.SetModuleFeature(&appearanceMod, hostAppearanceFeature{})
		}
		modules = append(modules, appearanceMod)
	}

	if cfg.enableSQLInspector {
		modules = append(modules, SQLInspectorModule(cfg.sqlInspectorOpts...))
	}

	if full {
		modules = appendFullOperationalModules(modules, cfg)
	}

	return append(modules, cfg.extraModules...)
}

func appendPresetAccessModules(modules []Module, cfg presetConfig) []Module {
	var accessCfg access.Config
	if cfg.accessConfig != nil {
		accessCfg = *cfg.accessConfig
		if cfg.withoutStarterRoles {
			accessCfg.SeedStarterRoles = false
		}
	} else {
		accessCfg.SeedStarterRoles = !cfg.withoutStarterRoles
	}
	if cfg.independentAuth != nil && !accessCfg.Headless && !accessCfg.Administrators {
		accessCfg.Administrators = true
	}
	modules = append(modules, access.Module(accessCfg))
	if !cfg.withoutRolePreview && !accessCfg.Headless {
		modules = append(modules, RolePreview())
	}
	return modules
}

func appendFullOperationalModules(modules []Module, cfg presetConfig) []Module {
	if !cfg.withoutOperations {
		opsCfg := operations.Config{Connection: "database", Disk: "local", Retention: 24 * time.Hour}
		if cfg.operationsConfig != nil {
			opsCfg = *cfg.operationsConfig
		}
		modules = append(modules, operations.Module(opsCfg))
	}

	wantQueues := !cfg.withoutQueueMonitor
	wantWorkflows := !cfg.withoutWorkflowMonitor
	if wantQueues || wantWorkflows {
		modules = append(modules, Module{
			ID: monitoringGroupID,
			Navigation: []Navigation{{
				ID:     monitoringGroupID,
				Group:  true,
				Title:  "Monitoring",
				Titles: map[string]string{"ru": "Мониторинг"},
				Parent: HomeDestination,
				Order:  84,
			}},
		})
	}

	var wfPolicy *monitor.WorkflowConfig
	if wantWorkflows {
		wfMod, resolvedPolicy := buildPresetWorkflowMonitor(cfg.workflowConfig)
		wfPolicy = &resolvedPolicy
		modules = append(modules, wfMod)
	}

	if wantQueues {
		qOpts := monitor.QueueOptions{
			Targets: []monitor.QueueTarget{{Title: "Default queue", DatabaseJobs: true, Workflows: wfPolicy}},
		}
		if cfg.queueOptions != nil {
			qOpts = *cfg.queueOptions
		}
		qMod := monitor.Queues(qOpts)
		reparentHomeNavigation(&qMod, monitoringGroupID)
		modules = append(modules, qMod)
	}
	return modules
}

func buildPresetWorkflowMonitor(override *monitor.WorkflowConfig) (Module, monitor.WorkflowConfig) {
	wf := monitor.WorkflowConfig{
		Scenarios: map[string]monitor.WorkflowScenario{
			monitor.AdminInvitationWorkflowName: monitor.AdminInvitationScenario(),
		},
		DefaultJournalSummary: true,
	}
	if override != nil {
		wf = *override
		wf.Scenarios = maps.Clone(wf.Scenarios)
		if wf.Scenarios == nil {
			wf.Scenarios = map[string]monitor.WorkflowScenario{}
		}
		if _, exists := wf.Scenarios[monitor.AdminInvitationWorkflowName]; !exists {
			wf.Scenarios[monitor.AdminInvitationWorkflowName] = monitor.AdminInvitationScenario()
		}
	}
	wfMod := monitor.Workflows(wf)
	reparentHomeNavigation(&wfMod, monitoringGroupID)
	return wfMod, wf
}

func reparentHomeNavigation(m *Module, parentGroupID string) {
	for i := range m.Navigation {
		if m.Navigation[i].Parent == HomeDestination {
			m.Navigation[i].Parent = parentGroupID
		}
	}
}
