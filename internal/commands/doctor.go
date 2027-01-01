package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/internal/clientbundle"
	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// DoctorResource summarizes one compiled CRUD resource for diagnostics.
type DoctorResource struct {
	Key              string   `json:"key"`
	FieldCount       int      `json:"fieldCount"`
	CustomComponents []string `json:"customComponents,omitempty"`
}

// ClientMetadata describes the installed server and the selected client.
// Versions are diagnostic. Resource compatibility depends on capabilities.
type ClientMetadata struct {
	GoModuleVersion      string   `json:"goModuleVersion,omitempty"`
	SDKVersion           string   `json:"sdkVersion,omitempty"`
	SDKFingerprint       string   `json:"sdkFingerprint,omitempty"`
	Capabilities         []string `json:"capabilities"`
	RequiredCapabilities []string `json:"requiredCapabilities"`
	AssetStatus          string   `json:"assetStatus"`
}

// DoctorSnapshot captures panel wiring collected during registration for flint:doctor.
type DoctorSnapshot struct {
	ClientMetadata
	routes                 []string
	fetchRoutes            func() []string
	translations           DoctorCheck
	models                 map[string]laravelmodel.Compiled
	capabilityErrors       []string
	ssoReady               map[string]func(context.Context) error
	ssoCallbacks           map[string]string
	moduleChecks           []func(context.Context, bool) []panelweb.DoctorCheck
	uploadCheckers         []resource.UploadDoctorChecker
	unguardedWidgets       []string
	inspectorInstalled     func() bool
	tables                 map[string][]string
	histories              []auditTarget
	imports                []importTarget
	Client                 string
	BundleError            string
	Contract               int
	BundleVersion          string
	VerifiedAssets         int
	CustomClient           bool
	BasePath               string
	TablePrefix            string
	IndependentAuth        bool
	HasAccess              bool
	HasAuthMail            bool
	InvitationsEnabled     bool
	OriginError            string
	InspectorQueries       bool
	RequiresServerRuntime  bool
	AppEnv                 string
	AppURL                 string
	QueueDefault           string
	WorkflowStore          string
	OperationsTarget       string
	EmbeddedOpsMaintenance bool
	EmbeddedOpsError       string
	ViteConfigured         bool
	ViteHotFile            string
	Modules                []string
	RouteCount             int
	NavigationCount        int
	MigrationNames         []string
	ManifestPages          []string
	ManifestSlots          []string
	ManifestComponents     []string
	RequiredPages          map[string]string
	RequiredSlots          map[string]string
	RequiredSettings       map[string]string
	RequiredWidgets        map[string]string
	Resources              []DoctorResource
}

// DoctorCheck is a single diagnostic check result.
type DoctorCheck struct {
	Connection string   `json:"connection,omitempty"`
	Table      string   `json:"table,omitempty"`
	ID         string   `json:"id"`
	Status     string   `json:"status"`
	Message    string   `json:"message"`
	Details    []string `json:"details,omitempty"`
}

// DoctorSummary counts diagnostic outcomes.
type DoctorSummary struct {
	OK   int `json:"ok"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
}

// DoctorInfo summarizes runtime metadata reported by flint:doctor.
type DoctorInfo struct {
	ClientMetadata
	Client          string           `json:"client"`
	Contract        int              `json:"contract"`
	BundleVersion   string           `json:"bundleVersion"`
	VerifiedAssets  int              `json:"verifiedAssets"`
	CustomClient    bool             `json:"customClient"`
	BasePath        string           `json:"basePath"`
	TablePrefix     string           `json:"tablePrefix"`
	IndependentAuth bool             `json:"independentAuth"`
	AppEnv          string           `json:"appEnv"`
	Modules         []string         `json:"modules"`
	RouteCount      int              `json:"routeCount"`
	NavigationCount int              `json:"navigationCount"`
	Resources       []DoctorResource `json:"resources"`
}

// DoctorReport is the structured output of flint:doctor --json.
type DoctorReport struct {
	OK      bool          `json:"ok"`
	Summary DoctorSummary `json:"summary"`
	Info    DoctorInfo    `json:"info"`
	Checks  []DoctorCheck `json:"checks"`
}

type doctorCommand struct {
	snapshot     DoctorSnapshot
	expectations []expectation
	fields       string
	prefix       indexPrefix
	asJSON       bool
	strict       bool
}

const (
	statusOK   = "ok"
	statusWarn = "warn"
	statusFail = "fail"

	checkClientBundleID = "client.bundle"
	checkConfigVite     = "config.vite"
	checkDBConnection   = "database.connection"
	checkDBMigrations   = "database.migrations"
)

// DoctorCommand returns the flint:doctor Artisan diagnostic command.
func DoctorCommand(snapshot DoctorSnapshot) laravel.Command {
	return &doctorCommand{snapshot: snapshot}
}

func (*doctorCommand) Name() string { return "flint:doctor" }

func (*doctorCommand) Description() string {
	return "Inspect Flint panel configuration, client bundle parity, modules, and migrations."
}

func (c *doctorCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.strict, "strict", false, "Require applied migrations and the installed modules on their writers")
	flags.BoolVar(&c.asJSON, "json", false, "Emit machine-readable JSON diagnostics")
	c.expectations = nil
	flags.Func("expect-go", "Match the installed Flint Go module (vX.Y.Z)", c.expect("expect-go"))
	flags.Func("expect-sdk", "Match the client SDK version (X.Y.Z)", c.expect("expect-sdk"))
	flags.Func("expect-fingerprint", "Match the SDK source SHA-256", c.expect("expect-fingerprint"))
	flags.Func("require-capability", "Require a client capability (repeatable)", c.expect("require-capability"))
	flags.Func("require-route", "Require a named panel route METHOD:name (repeatable)", c.expect("require-route"))
	flags.Func("require-fetch", "Require a fetch declaration host|site:METHOD:name (repeatable)", c.expect("require-fetch"))
	c.fields = ""
	flags.Func("fields", "Inspect one `resource` and check columns with --strict", func(value string) error {
		if c.fields != "" || !identifier.Resource.MatchString(value) {
			return errors.New("flint: --fields requires a single resource key")
		}
		c.fields = value
		return nil
	})
	c.prefix = indexPrefix{}
	flags.Func("index-prefix", "Inspect leading columns (`table:col1,col2`) on the default writer (advisory)",
		c.prefix.set)
}

func (c *doctorCommand) Run(ctx context.Context, output *console.Console) error {
	if c.fields != "" {
		if len(c.expectations) > 0 {
			return errors.New("flint: --fields cannot be combined with upgrade checks")
		}
		return c.describeFields(ctx, output)
	}
	report := evaluateDoctor(ctx, c.snapshot, c.strict, c.prefix, c.expectations)
	if c.asJSON {
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fmt.Errorf("flint: encode doctor report: %w", err)
		}
		output.Line(string(raw))
	} else {
		printDoctorReport(output, report)
	}
	if !report.OK {
		return console.Exit(1)
	}
	return nil
}

func evaluateDoctor(ctx context.Context, s DoctorSnapshot, strict bool, prefix indexPrefix,
	expected []expectation,
) DoctorReport {
	checks := make([]DoctorCheck, 0, 10)
	checks = append(checks,
		checkClientBundle(s),
		checkManifestParity(s),
		checkConfigAndVite(s),
		checkRegistryInventory(s),
	)
	checks = append(checks, s.upgradeChecks(expected)...)
	if originCheck, has := checkOriginAndHTTPS(s, strict); has {
		checks = append(checks, originCheck)
	}
	if featureCheck, has := checkFeatureWiring(s); has {
		checks = append(checks, featureCheck)
	}
	if s.InspectorQueries && (s.inspectorInstalled == nil || !s.inspectorInstalled()) {
		checks = append(checks, DoctorCheck{
			ID:     "inspector.listener",
			Status: statusWarn,
			Message: "SQL Inspector is configured but QueryListener is not installed; " +
				"start via panel.Run(options) or call panel.InstallOptions(&options) before laravel.New",
		})
	}
	if len(s.unguardedWidgets) > 0 {
		checks = append(checks, DoctorCheck{
			ID:     "dashboard.widgets",
			Status: statusWarn,
			Message: fmt.Sprintf(
				"%d dashboard widget(s) have no explicit Permission, Authorize or ForResource under Access",
				len(s.unguardedWidgets),
			),
			Details: slices.Clone(s.unguardedWidgets),
		})
	}
	if s.RequiresServerRuntime {
		checks = append(checks, DoctorCheck{
			ID:     "runtime.lifecycle",
			Status: statusOK,
			Message: "Background runtime required (Access/IndependentAuth/module runtime): " +
				"start HTTP servers via panel.Run(options) or panel.RunServerRuntime",
		})
	}
	if strict {
		checks = append(checks, strictStorage(ctx, s)...)
	} else {
		checks = append(checks, checkDatabase(ctx, s)...)
		checks = append(checks, checkAuditTargets(ctx, s.histories)...)
		checks = append(checks, checkImportTargets(ctx, s.TablePrefix, s.imports)...)
		if slices.Contains(s.Modules, "flint.operations") {
			checks = append(checks, checkExecutionQueue(ctx, s.TablePrefix))
		}
	}

	for _, key := range slices.Sorted(maps.Keys(s.ssoReady)) {
		check := DoctorCheck{ID: "auth.sso." + key, Status: statusOK, Message: "SSO provider ready"}
		if cb := s.ssoCallbacks[key]; cb != "" {
			check.Details = append(check.Details, "Callback URL: "+cb)
		}
		if err := s.ssoReady[key](ctx); err != nil {
			// Provider errors can contain credentials, endpoint URLs or responses.
			check.Status, check.Message = statusWarn, "SSO provider unavailable. Verify its configuration and connectivity."
		}
		checks = append(checks, check)
	}

	checks = append(checks, collectCustomDoctorChecks(ctx, s, strict)...)

	if prefix.table != "" {
		checks = append(checks, prefix.check(ctx))
	}

	var summary DoctorSummary
	for _, check := range checks {
		switch check.Status {
		case statusOK:
			summary.OK++
		case statusWarn:
			summary.Warn++
		case statusFail:
			summary.Fail++
		}
	}

	return DoctorReport{
		OK:      summary.Fail == 0,
		Summary: summary,
		Info: DoctorInfo{
			ClientMetadata:  s.ClientMetadata,
			Client:          s.Client,
			Contract:        s.Contract,
			BundleVersion:   s.BundleVersion,
			VerifiedAssets:  s.VerifiedAssets,
			CustomClient:    s.CustomClient,
			BasePath:        s.BasePath,
			TablePrefix:     s.TablePrefix,
			IndependentAuth: s.IndependentAuth,
			AppEnv:          s.AppEnv,
			Modules:         slices.Clone(s.Modules),
			RouteCount:      s.RouteCount,
			NavigationCount: s.NavigationCount,
			Resources:       slices.Clone(s.Resources),
		},
		Checks: checks,
	}
}

func collectCustomDoctorChecks(ctx context.Context, s DoctorSnapshot, strict bool) []DoctorCheck {
	var checks []DoctorCheck
	seen := make(map[string]bool)
	appendCheck := func(id, status, message string, details []string) {
		if seen[id] {
			return
		}
		seen[id] = true
		checks = append(checks, DoctorCheck{
			ID:      id,
			Status:  normalizeDoctorStatus(status),
			Message: message,
			Details: slices.Clone(details),
		})
	}
	for _, runCheck := range s.moduleChecks {
		for _, c := range runCheck(ctx, strict) {
			appendCheck(c.ID, c.Status, c.Message, c.Details)
		}
	}
	for _, checker := range s.uploadCheckers {
		for _, c := range checker.CheckUploadStorage(ctx, strict) {
			appendCheck(c.ID, c.Status, c.Message, c.Details)
		}
	}
	return checks
}

func checkClientBundle(s DoctorSnapshot) DoctorCheck {
	if s.BundleError != "" {
		return DoctorCheck{
			ID:      checkClientBundleID,
			Status:  statusFail,
			Message: s.BundleError,
		}
	}
	if s.Client != ClientReact && s.Client != ClientVue {
		return DoctorCheck{
			ID:      checkClientBundleID,
			Status:  statusFail,
			Message: fmt.Sprintf("Unsupported client %q", s.Client),
		}
	}
	if s.AssetStatus == development {
		return DoctorCheck{ID: checkClientBundleID, Status: statusWarn, Message: "Local HMR active, installed assets not inspected."}
	}
	if s.Contract != clientbundle.Contract {
		return DoctorCheck{
			ID: checkClientBundleID, Status: statusFail,
			Message: fmt.Sprintf("Expected client contract %d, found %d", clientbundle.Contract, s.Contract),
		}
	}
	inventory := fmt.Sprintf("%d verified assets", s.VerifiedAssets)
	if s.VerifiedAssets == 0 {
		inventory = "legacy manifest without asset hashes"
	}
	source := "embedded"
	if s.CustomClient {
		source = "custom"
	}
	var details []string
	if s.GoModuleVersion != "" {
		details = append(details, "Flint Go module "+s.GoModuleVersion)
	}
	if s.SDKVersion != "" {
		details = append(details, "SDK "+s.SDKVersion)
	}
	if s.SDKFingerprint != "" {
		details = append(details, "SDK source SHA-256 "+s.SDKFingerprint)
	}
	if len(s.RequiredCapabilities) != 0 {
		details = append(details, "Required capabilities "+strings.Join(s.RequiredCapabilities, ", "))
	}
	if len(s.Capabilities) != 0 {
		details = append(details, "Capabilities "+strings.Join(s.Capabilities, ", "))
	}
	return DoctorCheck{
		ID:      checkClientBundleID,
		Status:  statusOK,
		Details: details,
		Message: fmt.Sprintf(
			"%s client (%s, contract %d, %d pages, %d slots, %d field components, %s)",
			s.Client, source, s.Contract, len(s.ManifestPages), len(s.ManifestSlots), len(s.ManifestComponents), inventory,
		),
	}
}

const clientManifestCheckID = "client.manifest"

func checkManifestParity(s DoctorSnapshot) DoctorCheck {
	if s.AssetStatus == development || s.AssetStatus == unavailableAssets {
		return DoctorCheck{
			ID:      clientManifestCheckID,
			Status:  statusWarn,
			Message: "Skipped manifest parity check because no installed manifest is available.",
		}
	}
	missing := slices.Clone(s.capabilityErrors)
	for _, page := range slices.Sorted(maps.Keys(s.RequiredPages)) {
		if !slices.Contains(s.ManifestPages, page) {
			missing = append(missing, fmt.Sprintf("page %q (required by %s)", page, s.RequiredPages[page]))
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(s.RequiredSlots)) {
		if !slices.Contains(s.ManifestSlots, slot) {
			missing = append(missing, fmt.Sprintf("slot %q (required by %s)", slot, s.RequiredSlots[slot]))
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(s.RequiredSettings)) {
		if !slices.Contains(s.ManifestSlots, slot) {
			missing = append(missing, fmt.Sprintf("setting component %q (required by %s)", slot, s.RequiredSettings[slot]))
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(s.RequiredWidgets)) {
		if !slices.Contains(s.ManifestSlots, slot) {
			missing = append(missing, fmt.Sprintf("widget component %q (required by %s)", slot, s.RequiredWidgets[slot]))
		}
	}
	for _, res := range s.Resources {
		for _, comp := range res.CustomComponents {
			if !slices.Contains(s.ManifestComponents, comp) {
				missing = append(missing, fmt.Sprintf("field component %q (resource %s)", comp, res.Key))
			}
		}
	}
	if len(missing) > 0 {
		return DoctorCheck{
			ID:      clientManifestCheckID,
			Status:  statusFail,
			Message: fmt.Sprintf("Client manifest is missing %d required UI component(s) or capabilities", len(missing)),
			Details: missing,
		}
	}
	if s.BundleError != "" {
		return DoctorCheck{
			ID: clientManifestCheckID, Status: statusWarn,
			Message: "Cannot confirm manifest parity because the panel failed to compile with this client.",
		}
	}
	return DoctorCheck{
		ID:      clientManifestCheckID,
		Status:  statusOK,
		Message: "All required UI components and capabilities are present in the manifest",
	}
}

func checkConfigAndVite(s DoctorSnapshot) DoctorCheck {
	env := s.AppEnv
	if env == "" {
		env = "unknown"
	}
	if s.ViteHotFile != "" && !strings.EqualFold(env, "local") {
		if _, err := os.Stat(s.ViteHotFile); err == nil {
			if strings.EqualFold(env, "production") {
				return DoctorCheck{
					ID:      checkConfigVite,
					Status:  statusFail,
					Message: fmt.Sprintf("Vite hot file %q exists while APP_ENV=production; remove it from deployed artifacts", s.ViteHotFile),
				}
			}
			return DoctorCheck{
				ID:      checkConfigVite,
				Status:  statusWarn,
				Message: fmt.Sprintf("Vite hot file %q exists while APP_ENV=%s (ignored outside local)", s.ViteHotFile, env),
			}
		}
	}
	if s.ViteConfigured && strings.EqualFold(env, "production") {
		return DoctorCheck{
			ID:      checkConfigVite,
			Status:  statusWarn,
			Message: "Config.Vite is set while APP_ENV=production (fail-closed; embedded assets are served)",
		}
	}
	authMode := "host-auth"
	if s.IndependentAuth {
		authMode = "independent-auth"
	}
	return DoctorCheck{
		ID:     "config.panel",
		Status: statusOK,
		Message: fmt.Sprintf(
			"basePath=%s tablePrefix=%s auth=%s env=%s",
			s.BasePath, s.TablePrefix, authMode, env,
		),
	}
}

func checkRegistryInventory(s DoctorSnapshot) DoctorCheck {
	if len(s.Modules) == 0 {
		return DoctorCheck{
			ID:      "registry.modules",
			Status:  statusWarn,
			Message: "No optional Flint modules installed",
		}
	}
	return DoctorCheck{
		ID:     "registry.modules",
		Status: statusOK,
		Message: fmt.Sprintf(
			"%d module(s), %d route(s), %d navigation item(s), %d resource(s)",
			len(s.Modules), s.RouteCount, s.NavigationCount, len(s.Resources),
		),
	}
}

func checkDatabase(ctx context.Context, s DoctorSnapshot) []DoctorCheck {
	conn := resolveOptionalDB(ctx)
	if conn == nil {
		return []DoctorCheck{{
			ID:      checkDBConnection,
			Status:  statusWarn,
			Message: "Database is not configured for this command context",
		}}
	}

	hasMigrations, err := schema.HasTable(ctx, "migrations")
	if err != nil {
		return []DoctorCheck{{
			ID:      checkDBConnection,
			Status:  statusFail,
			Message: fmt.Sprintf("Database query failed: %v", err),
		}}
	}

	checks := []DoctorCheck{{
		ID:      checkDBConnection,
		Status:  statusOK,
		Message: fmt.Sprintf("Connected (%s)", conn.Dialect()),
	}}

	if len(s.MigrationNames) == 0 {
		return checks
	}
	if !hasMigrations {
		return append(checks, DoctorCheck{
			ID:      checkDBMigrations,
			Status:  statusWarn,
			Message: fmt.Sprintf("Migrations table missing; %d Flint migration(s) pending (run migrate)", len(s.MigrationNames)),
		})
	}

	applied, err := db.Table("migrations").On(conn).Pluck[string](ctx, "migration")
	if err != nil {
		return append(checks, DoctorCheck{
			ID:      checkDBMigrations,
			Status:  statusFail,
			Message: fmt.Sprintf("Could not read migrations table: %v", err),
		})
	}
	appliedSet := make(map[string]struct{}, len(applied))
	for _, name := range applied {
		appliedSet[name] = struct{}{}
	}
	var pending []string
	for _, name := range s.MigrationNames {
		if _, ok := appliedSet[name]; !ok {
			pending = append(pending, name)
		}
	}
	if len(pending) > 0 {
		return append(checks, DoctorCheck{
			ID:      checkDBMigrations,
			Status:  statusWarn,
			Message: fmt.Sprintf("%d of %d Flint migration(s) pending (run migrate)", len(pending), len(s.MigrationNames)),
			Details: pending,
		})
	}
	return append(checks, DoctorCheck{
		ID:      checkDBMigrations,
		Status:  statusOK,
		Message: fmt.Sprintf("All %d Flint migration(s) applied", len(s.MigrationNames)),
	})
}

func normalizeDoctorStatus(status string) string {
	switch status {
	case statusOK, statusWarn, statusFail:
		return status
	default:
		return statusWarn
	}
}

func checkOriginAndHTTPS(s DoctorSnapshot, strict bool) (DoctorCheck, bool) {
	if s.OriginError != "" {
		st := statusWarn
		if strict {
			st = statusFail
		}
		return DoctorCheck{
			ID:      "config.origin",
			Status:  st,
			Message: s.OriginError,
			Details: []string{"APP_URL=" + s.AppURL},
		}, true
	}
	if strings.EqualFold(s.AppEnv, "production") && s.AppURL != "" && !strings.HasPrefix(s.AppURL, "https://") {
		return DoctorCheck{
			ID:      "config.origin",
			Status:  statusWarn,
			Message: "APP_URL does not use https:// in production; verify reverse proxy and TLS settings",
			Details: []string{"APP_URL=" + s.AppURL},
		}, true
	}
	return DoctorCheck{}, false
}

func checkFeatureWiring(s DoctorSnapshot) (DoctorCheck, bool) {
	var details []string
	if s.IndependentAuth && !s.InvitationsEnabled {
		switch {
		case !s.HasAccess:
			details = append(details, "Admin invitations disabled (missing dependency: access.Module)")
		case !s.HasAuthMail:
			details = append(details, "Admin invitations disabled (missing dependency: adminauth Security.Mail)")
		default:
			details = append(details, "Admin invitations disabled (disabled by application config)")
		}
	}
	if s.EmbeddedOpsError != "" {
		return DoctorCheck{
			ID:      "config.features",
			Status:  statusFail,
			Message: s.EmbeddedOpsError,
			Details: details,
		}, true
	}
	if s.OperationsTarget != "" {
		if s.EmbeddedOpsMaintenance {
			details = append(details, fmt.Sprintf(
				"flint.operations (%s) maintenance enabled via WithEmbeddedBackground", s.OperationsTarget,
			))
		} else {
			details = append(details, fmt.Sprintf(
				"flint.operations (%s) requires an external queue:work process (or WithEmbeddedBackground with OperationsMaintenance: true)",
				s.OperationsTarget,
			))
		}
	}
	if s.QueueDefault != "" && s.QueueDefault != "sync" && !slices.Contains(s.Modules, "flint.queues") {
		details = append(details, fmt.Sprintf(
			"Queue connection %q is active without monitor.Queues (optional recommendation)", s.QueueDefault,
		))
	}
	if len(details) == 0 {
		return DoctorCheck{}, false
	}
	return DoctorCheck{
		ID:      "config.features",
		Status:  statusOK,
		Message: "Optional panel features and dependencies",
		Details: details,
	}, true
}

func resolveOptionalDB(ctx context.Context) (conn *db.DB) {
	defer func() {
		if recover() != nil {
			conn = nil
		}
	}()
	return db.From(ctx)
}

func printDoctorReport(output *console.Console, report DoctorReport) {
	output.Line(fmt.Sprintf("Flint Doctor (%s, base=%s)", report.Info.Client, report.Info.BasePath))
	for _, check := range report.Checks {
		tag := "[OK]"
		switch check.Status {
		case statusWarn:
			tag = "[WARN]"
		case statusFail:
			tag = "[FAIL]"
		}
		output.Line(fmt.Sprintf("%s %s: %s", tag, check.ID, check.Message))
		for _, detail := range check.Details {
			output.Line("  - " + detail)
		}
	}
	output.Line(fmt.Sprintf(
		"Summary: %d ok, %d warn, %d fail",
		report.Summary.OK, report.Summary.Warn, report.Summary.Fail,
	))
}
