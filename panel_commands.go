package flint

import (
	"context"
	"fmt"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/commands"
	"github.com/gratiflow/flint-go/internal/embeddedbg"
	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	inttokens "github.com/gratiflow/flint-go/internal/modules/apitokens"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbaccache"
	"github.com/gratiflow/flint-go/internal/rbacsql"
)

func (p *Panel) registerCommands(
	registrar *laravel.Registrar,
	handler *panelHandler,
	bundle clientBundle,
	bundleErrText string,
	prefix string,
	invitation *invitationPanel,
) {
	security := handler.config.adminSecurity
	ssoReady := make(map[string]func(context.Context) error, len(p.config.adminSSO))
	ssoCallbacks := make(map[string]string, len(p.config.adminSSO))
	appCfg := registrar.Config()
	origin := strings.TrimRight(appCfg.App.URL, "/")
	for _, provider := range p.config.adminSSO {
		ssoReady[provider.Key] = provider.Ready
		callback := panelweb.URL(p.config.BasePath, provider.CallbackPath())
		if origin != "" {
			ssoCallbacks[provider.Key] = origin + callback
		} else {
			ssoCallbacks[provider.Key] = callback
		}
	}
	var originErrText string
	if err := p.validateIndependentOrigin(appCfg.App); err != nil {
		originErrText = err.Error()
	}
	needsRuntime := p.config.access != nil || p.config.independentAuth ||
		slices.ContainsFunc(p.modules, func(m Module) bool { return m.ServerRuntime != nil })
	opsTarget, embeddedOpsMaintenance, embeddedOpsErr := inspectOperationsRuntime(appCfg, handler, p.modules)
	doctor := commands.Snapshot(commands.DoctorConfig{
		Locales: handler.config.locales, FetchRoutes: handler.doctorFetchRoutes,
		RequiredCapabilities: handler.moduleCapabilities(),
		Journal:              p.config.Journal, AuditSources: handler.operations.auditLog.Databases(),
		Client: p.config.Client, CustomClient: p.config.ClientFS != nil, BasePath: p.config.BasePath, TablePrefix: prefix,
		AppEnv: string(appCfg.App.Env), AppURL: appCfg.App.URL,
		QueueDefault: appCfg.Queue.Default, WorkflowStore: appCfg.Workflow.Store,
		OperationsTarget: opsTarget, EmbeddedOpsMaintenance: embeddedOpsMaintenance, EmbeddedOpsError: embeddedOpsErr,
		Vite: p.config.Vite, BuiltInAccess: p.setupUsesBuiltInAccess(), HasAccess: p.config.access != nil,
		IndependentAuth: p.config.independentAuth, HasAuthMail: p.config.adminSecurity.Mail != nil,
		InvitationsEnabled: p.config.adminInvitations, OriginError: originErrText,
		InspectorQueries:      p.config.Inspector.QueriesEnabled(),
		InspectorInstalled:    p.config.Inspector.Installed,
		RequiresServerRuntime: needsRuntime, SSOReady: ssoReady, SSOCallbacks: ssoCallbacks, BundleError: bundleErrText,
		SSO: append(p.config.adminSSO.LinkMigrations(), p.config.adminSSO.Migrations()...),
	}, handler.registry, bundle, handler.operations.resources)
	registrar.Commands(
		commands.InstallCommand(p.config.Client, scaffoldFiles),
		commands.UpgradeCommand(p.config.Client, scaffoldFiles),
		commands.PrepareCommand(p.config.Client, scaffoldFiles),
		commands.MakeResourceCommand(),
		commands.MakePageCommand(string(p.config.Client), p.config.access != nil),
		commands.MakeModuleCommand(p.config.access != nil),
		commands.MakeWidgetCommand(string(p.config.Client), p.config.access != nil),
		commands.MakeFieldCommand(string(p.config.Client)),
		commands.MakeCellCommand(string(p.config.Client)),
		commands.MakeGridCommand(p.config.access != nil),
		commands.MakeFormCommand(p.config.access != nil),
		commands.MakeActionCommand(),
		commands.MakeRelationManagerCommand(),
		commands.DoctorCommand(doctor),
	)
	registrar.Commands(p.accessBootstrapCommand(prefix))

	admin := append(
		p.adminProvisionCommands(prefix),
		adminauth.ListCommand(prefix),
		adminauth.MFAResetCommand(prefix, security),
	)
	for _, command := range admin {
		registrar.Commands(commands.Require(command, p.config.independentAuth,
			"enable IndependentAuth (FLINT_INDEPENDENT_AUTH=true in the starter)"))
	}
	pwdEnabled := p.config.independentAuth && p.config.adminSignInMode != modadminauth.SignInSSOOnly
	pwdReason := "enable IndependentAuth (FLINT_INDEPENDENT_AUTH=true in the starter)"
	if p.config.independentAuth && p.config.adminSignInMode == modadminauth.SignInSSOOnly {
		pwdReason = "local passwords are disabled when SignInMode is SignInSSOOnly"
	}
	registrar.Commands(commands.Require(
		adminauth.PasswordCommandWithHasher(prefix, security, p.config.adminPasswordHasher), pwdEnabled, pwdReason,
	))

	recovery := invitation.RecoveryCommand()
	registrar.Commands(commands.Require(recovery, invitation != nil,
		"enable AdminInvitations (FLINT_ADMIN_INVITATIONS=true in the starter)"))
}

func (h *panelHandler) moduleCapabilities() []string {
	var required []string
	if h.config.independentAuth && h.config.adminLogoutMode == modadminauth.LogoutChoice {
		required = append(required, "logoutChoice")
	}
	if service := h.operations.background; service != nil && service.HasExternalSources() {
		required = append(required, "externalOperations")
	}
	for _, m := range h.registry.Ordered {
		if feature, ok := panelweb.ModuleFeature(m).(inttokens.Feature); ok && feature.Independent {
			required = append(required, "independentApiTokens")
		}
	}
	return required
}

// Laravel registers application routes after package commands. Read the
// projection at invocation time, without executing handlers or policies.
func (h *panelHandler) doctorFetchRoutes() []string {
	var declarations []string
	if h.fetchRoutes != nil {
		for _, route := range h.fetchRoutes() {
			if method := route.targetMethod(); method != "" && route.name != "" {
				declarations = append(declarations, route.scope+":"+method+":"+route.name)
			}
		}
	}
	return declarations
}

func (p *Panel) accessBootstrapCommand(prefix string) laravel.Command {
	var verify func(context.Context, Principal) error
	if p.config.access != nil {
		verify = p.config.access.VerifyBootstrapTarget
	}
	independent := p.config.independentAuth
	requireVerifier := !independent || p.hasCustomAdmission() || p.config.Authorize != nil
	publish := func(ctx context.Context, generation uint64) error {
		bus, err := p.accessBus(ctx, prefix)
		if err != nil {
			return err
		}
		return rbaccache.Publish(ctx, bus, generation)
	}
	command := rbacsql.BootstrapCommand(prefix, independent, !p.hasCustomAdmission(), verify, publish, p.starterRoles)
	if !p.setupUsesBuiltInAccess() {
		return commands.Require(command, false, "configure built-in Flint Access (without a custom source)")
	}
	return commands.Require(command, !requireVerifier || verify != nil, "configure Access.VerifyBootstrapTarget")
}

// isNonServerCLIArgs reports whether argv invokes an Artisan or host CLI command
// rather than starting the HTTP server (serve) or running go test binaries.
func isNonServerCLIArgs(args []string) bool {
	for _, raw := range args {
		cmd := strings.TrimSpace(raw)
		if cmd == "" || strings.HasPrefix(cmd, "-") {
			continue
		}
		return cmd != "serve"
	}
	return false
}

// isCLIScaffoldingArgs reports whether argv invokes an Artisan scaffolding,
// upgrade, listing, or diagnostic command that should remain runnable before
// client UI assets have been built.
func isCLIScaffoldingArgs(args []string) bool {
	for _, raw := range args {
		cmd := strings.TrimSpace(raw)
		if cmd == "" || strings.HasPrefix(cmd, "-") {
			continue
		}
		switch cmd {
		case "list", "help", "migrate", "flint:install", "flint:prepare-ui", "flint:upgrade", "flint:doctor",
			"flint:invitations:recover":
			return true
		}
		return strings.HasPrefix(cmd, "flint:make:") || strings.HasPrefix(cmd, "flint:admin:")
	}
	return false
}

func inspectOperationsRuntime(
	appCfg *config.Config, handler *panelHandler, modules []Module,
) (target string, embeddedMaintenance bool, errText string) {
	insp := embeddedbg.Inspect(modules)
	bg := handler.operations.background
	if bg == nil {
		if insp.OperationsMaintenance {
			return "", true, "flint: embedded background OperationsMaintenance requires operations.Module"
		}
		return "", false, ""
	}
	opsConn, opsQueue := bg.ResolvedQueue()
	if opsConn == "" {
		opsConn = appCfg.Queue.Default
	}
	if opsQueue == "" {
		if connCfg, ok := appCfg.Queue.Connections[opsConn]; ok && connCfg.Queue != "" {
			opsQueue = connCfg.Queue
		} else {
			opsQueue = "default"
		}
	}
	target = opsConn + ":" + opsQueue
	if !insp.OperationsMaintenance {
		return target, false, ""
	}
	for _, w := range insp.Queues {
		conn := strings.TrimSpace(w.Connection)
		if conn == "" {
			conn = appCfg.Queue.Default
		}
		if conn != opsConn {
			continue
		}
		queues := w.Queues
		if len(queues) == 0 {
			if connCfg, ok := appCfg.Queue.Connections[conn]; ok && connCfg.Queue != "" {
				queues = []string{connCfg.Queue}
			} else {
				queues = []string{"default"}
			}
		}
		if slices.Contains(queues, opsQueue) {
			return target, true, ""
		}
	}
	return target, true, fmt.Sprintf(
		"flint: embedded background OperationsMaintenance requires a queue worker polling connection %q queue %q",
		opsConn, opsQueue,
	)
}
