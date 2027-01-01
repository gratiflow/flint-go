package commands

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"runtime/debug"
	"slices"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/db"
	"go.laravel.com/vite"
	"golang.org/x/mod/semver"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/buildversion"
	"github.com/gratiflow/flint-go/internal/clientbundle"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelregistry"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbacsql"
	"github.com/gratiflow/flint-go/resource"
)

// DoctorConfig describes the selected panel and its optional migration sources.
type DoctorConfig struct {
	WidgetResources                           []resource.Descriptor
	RequiredPages                             []string
	Locales                                   locale.Options
	FetchRoutes                               func() []string
	RequiredCapabilities                      []string
	AuditSources                              map[string]*db.DB
	Journal                                   *audit.Journal
	Client                                    panelweb.Client
	CustomClient                              bool
	BasePath, TablePrefix, AppEnv, AppURL     string
	QueueDefault, WorkflowStore               string
	OperationsTarget                          string
	EmbeddedOpsMaintenance                    bool
	EmbeddedOpsError                          string
	Vite                                      *vite.Vite
	BuiltInAccess, HasAccess, IndependentAuth bool
	HasAuthMail, InvitationsEnabled           bool
	OriginError                               string
	InspectorQueries                          bool
	InspectorInstalled                        func() bool
	RequiresServerRuntime                     bool
	BundleError                               string
	SSO                                       []db.Migration
	SSOReady                                  map[string]func(context.Context) error
	SSOCallbacks                              map[string]string
}

// Snapshot captures immutable inputs for the diagnostic command at registration.
func Snapshot(cfg DoctorConfig, registry *panelregistry.Registry, bundle clientbundle.Bundle,
	models map[string]laravelmodel.Compiled,
) DoctorSnapshot {
	tables := rbacsql.RequiredTables(cfg.IndependentAuth, cfg.BuiltInAccess)
	modules, moduleChecks := snapshotModules(registry, tables)
	unguardedWidgets := snapshotUnguardedWidgets(cfg.HasAccess, registry)

	var journalMigrations []string
	var histories []auditTarget
	if cfg.Journal != nil {
		journalMigrations = appendUniqueMigrations(nil, cfg.Journal.Migrations())
		for _, key := range slices.Sorted(maps.Keys(cfg.AuditSources)) {
			histories = append(histories, auditTarget{
				name: key, connection: cfg.AuditSources[key],
				migrations: journalMigrations,
			})
		}
	}
	status := "legacy"
	switch {
	case bundle.DevHMR:
		bundle = clientbundle.Bundle{}
		status = development
		if cfg.BundleError != "" {
			status = unavailableAssets
		}
	case len(bundle.AssetHashes) > 0:
		status = "verified"
	}
	resSnap := snapshotResources(cfg.Journal != nil, journalMigrations, bundle, models)
	histories = append(histories, resSnap.histories...)

	// Record history may live on a business connection while export and
	// staff profile events are always written on the application connection.
	if len(journalMigrations) > 0 && slices.ContainsFunc(registry.Ordered, panelweb.WritesPanelJournal) &&
		!slices.ContainsFunc(histories, func(target auditTarget) bool { return target.connection == nil }) {
		histories = append(histories, auditTarget{name: panelWriter, migrations: journalMigrations, strictOnly: true})
	}

	migrationNames := collectSnapshotMigrations(cfg, registry, tables)

	var viteHotFile string
	if cfg.Vite != nil {
		viteHotFile = cfg.Vite.HotFile
	}

	pages := make(map[string]string, len(registry.Pages)+len(cfg.RequiredPages))
	for _, name := range cfg.RequiredPages {
		pages[name] = "registered module"
	}
	maps.Copy(pages, registry.Pages)
	for _, def := range cfg.WidgetResources {
		clientbundle.CollectRequirements(def, resSnap.required)
		if status != unavailableAssets && status != development {
			if err := bundle.CheckComponents(def); err != nil {
				resSnap.capabilityErrors = append(resSnap.capabilityErrors, err.Error())
			}
		}
	}
	meta := clientMetadata(bundle.Manifest)
	meta.AssetStatus = status
	if registry.Requirements().DashboardTables {
		cfg.RequiredCapabilities = append(slices.Clone(cfg.RequiredCapabilities), "dashboardTables")
	}
	for _, name := range cfg.RequiredCapabilities {
		resSnap.required[name] = true
		if !slices.Contains(meta.Capabilities, name) {
			resSnap.capabilityErrors = append(resSnap.capabilityErrors, "Missing capability "+name)
		}
	}
	meta.RequiredCapabilities = slices.AppendSeq([]string{}, maps.Keys(resSnap.required))
	slices.Sort(meta.RequiredCapabilities)
	routes := make([]string, 0, len(registry.Routes))
	for _, route := range registry.Routes {
		if name := panelweb.RouteName(route.Route); name != "" && name == route.Name {
			routes = append(routes, route.Method+":"+name)
		}
	}
	return DoctorSnapshot{
		ClientMetadata: meta,
		routes:         routes, fetchRoutes: cfg.FetchRoutes,
		translations:           checkTranslations(cfg.Locales),
		models:                 maps.Clone(models),
		capabilityErrors:       resSnap.capabilityErrors,
		ssoReady:               maps.Clone(cfg.SSOReady),
		ssoCallbacks:           maps.Clone(cfg.SSOCallbacks),
		moduleChecks:           moduleChecks,
		uploadCheckers:         resSnap.uploadCheckers,
		unguardedWidgets:       unguardedWidgets,
		tables:                 tables,
		histories:              histories,
		imports:                resSnap.imports,
		Client:                 string(cfg.Client),
		BundleError:            cfg.BundleError,
		Contract:               bundle.Contract,
		BundleVersion:          bundle.Version,
		VerifiedAssets:         len(bundle.AssetHashes),
		CustomClient:           cfg.CustomClient,
		BasePath:               cfg.BasePath,
		TablePrefix:            cfg.TablePrefix,
		IndependentAuth:        cfg.IndependentAuth,
		HasAccess:              cfg.HasAccess,
		HasAuthMail:            cfg.HasAuthMail,
		InvitationsEnabled:     cfg.InvitationsEnabled,
		OriginError:            cfg.OriginError,
		InspectorQueries:       cfg.InspectorQueries,
		inspectorInstalled:     cfg.InspectorInstalled,
		RequiresServerRuntime:  cfg.RequiresServerRuntime,
		AppEnv:                 cfg.AppEnv,
		AppURL:                 cfg.AppURL,
		QueueDefault:           cfg.QueueDefault,
		WorkflowStore:          cfg.WorkflowStore,
		OperationsTarget:       cfg.OperationsTarget,
		EmbeddedOpsMaintenance: cfg.EmbeddedOpsMaintenance,
		EmbeddedOpsError:       cfg.EmbeddedOpsError,
		ViteConfigured:         cfg.Vite != nil,
		ViteHotFile:            viteHotFile,
		Modules:                modules,
		RouteCount:             len(registry.Routes),
		NavigationCount:        len(registry.Navigation),
		MigrationNames:         migrationNames,
		ManifestPages:          slices.Clone(bundle.Pages),
		ManifestSlots:          slices.Clone(bundle.Slots),
		ManifestComponents:     slices.Clone(bundle.Components),
		RequiredPages:          pages,
		RequiredSlots:          maps.Clone(registry.SlotOwners),
		RequiredSettings:       maps.Clone(registry.SettingSlots),
		RequiredWidgets:        maps.Clone(registry.WidgetComponents),
		Resources:              resSnap.resources,
	}
}

func snapshotModules(
	registry *panelregistry.Registry, tables map[string][]string,
) ([]string, []func(context.Context, bool) []panelweb.DoctorCheck) {
	modules := make([]string, 0, len(registry.Ordered))
	var moduleChecks []func(context.Context, bool) []panelweb.DoctorCheck
	for _, mod := range registry.Ordered {
		modules = append(modules, mod.ID)
		maps.Copy(tables, panelweb.RequiredTables(mod))
		if mod.DoctorChecks != nil {
			moduleChecks = append(moduleChecks, mod.DoctorChecks)
		}
	}
	return modules, moduleChecks
}

func snapshotUnguardedWidgets(hasAccess bool, registry *panelregistry.Registry) []string {
	if !hasAccess {
		return nil
	}
	var unguarded []string
	for _, w := range registry.Widgets {
		if w.Permission == "" && w.Destination == "" && w.Authorize == nil {
			unguarded = append(unguarded, w.Key)
		}
	}
	return unguarded
}

type resourceSnapshot struct {
	required         map[string]bool
	resources        []DoctorResource
	histories        []auditTarget
	imports          []importTarget
	capabilityErrors []string
	uploadCheckers   []resource.UploadDoctorChecker
}

func snapshotResources(
	hasJournal bool,
	journalMigrations []string,
	bundle clientbundle.Bundle,
	models map[string]laravelmodel.Compiled,
) resourceSnapshot {
	snap := resourceSnapshot{required: make(map[string]bool), resources: make([]DoctorResource, 0, len(models))}
	seenCheckers := map[any]bool{}
	for _, key := range slices.Sorted(maps.Keys(models)) {
		def := models[key].Definition()
		clientbundle.CollectRequirements(def, snap.required)
		if err := bundle.CheckCapabilities(def); err != nil {
			snap.capabilityErrors = append(snap.capabilityErrors, err.Error())
		}
		if imp, ok := models[key].(laravelmodel.Importable); ok && imp.CanApplyImport() && imp.ImportConnection() != nil {
			snap.imports = append(snap.imports, importTarget{
				resource: key, connection: imp.ImportConnection(), queued: imp.CanQueueImport(),
			})
		}
		if hasJournal {
			if model, ok := models[key].(interface {
				laravelmodel.HistoryDatabase
				HasJournalHistory() bool
			}); ok && model.HasJournalHistory() {
				snap.histories = append(snap.histories, auditTarget{
					resource: key, name: model.HistoryConnectionName(), connection: model.HistoryConnection(),
					migrations: journalMigrations,
				})
			}
		}
		customComponents, checkers := snapshotFieldDiagnostics(def.Fields, seenCheckers)
		for _, comp := range def.ActionComponents {
			if !slices.Contains(customComponents, comp) {
				customComponents = append(customComponents, comp)
			}
		}
		snap.uploadCheckers = append(snap.uploadCheckers, checkers...)
		snap.resources = append(snap.resources, DoctorResource{
			Key:              def.Key,
			FieldCount:       len(def.Fields),
			CustomComponents: customComponents,
		})
	}
	return snap
}

func snapshotFieldDiagnostics(
	fields []resource.Field, seenCheckers map[any]bool,
) ([]string, []resource.UploadDoctorChecker) {
	var customComponents []string
	var uploadCheckers []resource.UploadDoctorChecker
	for _, field := range fields {
		for _, name := range []string{field.Component, field.DisplayComponent, field.IndexComponent} {
			if name != "" && !slices.Contains(customComponents, name) {
				customComponents = append(customComponents, name)
			}
		}
		if field.Upload != nil && field.Upload.Resumable != nil {
			if checker, ok := field.Upload.Resumable.(resource.UploadDoctorChecker); ok && !seenCheckers[checker] {
				seenCheckers[checker] = true
				uploadCheckers = append(uploadCheckers, checker)
			}
		}
	}
	return customComponents, uploadCheckers
}

func collectSnapshotMigrations(
	cfg DoctorConfig, registry *panelregistry.Registry, tables map[string][]string,
) []string {
	migrationNames := appendUniqueMigrations(make([]string, 0, len(registry.Migrations)), registry.Migrations)
	if cfg.BuiltInAccess {
		migrationNames = appendUniqueMigrations(migrationNames, rbacsql.Migrations())
	}
	if cfg.IndependentAuth {
		maps.Copy(tables, adminauth.RequiredTables(cfg.SSO != nil))
		migrationNames = appendUniqueMigrations(migrationNames, adminauth.Migrations())
		migrationNames = appendUniqueMigrations(migrationNames, rbacsql.AdminSetupMigrations())
		migrationNames = appendUniqueMigrations(migrationNames, cfg.SSO)
	}
	return migrationNames
}

func clientMetadata(m clientbundle.Manifest) ClientMetadata {
	info, _ := debug.ReadBuildInfo()
	flags := map[string]bool{
		"independentApiTokens": m.IndependentAPITokens,
		"externalOperations":   m.ExternalOperations,
		"actionEffects":        m.ActionEffects, "collectionActions": m.CollectionActions, "dashboardTables": m.DashboardTables,
		"collectionActionPlans": m.CollectionActionPlans,
		"actionFormState":       m.ActionFormState,
		"fullPageView":          m.FullPageView, "galleryEditor": m.GalleryEditor, "htmlEditor": m.HTMLEditor,
		"independentSections": m.IndependentSections, "jsonObjectField": m.JSONObjectField, "lazyDetail": m.LazyDetail,
		"logoutChoice": m.LogoutChoice, "mediaPreview": m.MediaPreview, "morphToSelect": m.MorphToSelect,
		"passwordField": m.PasswordField, "relationForms": m.RelationForms, "richTextLinks": m.RichTextLinks,
		"rowClick": m.RowClick, "scaledNumericFields": m.ScaledNumericFields, "slugEditor": m.SlugEditor,
		"softDeleteModes": m.SoftDeleteModes, "tableSummaries": m.TableSummaries, "treePicker": m.TreePicker,
	}
	enabled := make([]string, 0, len(flags))
	for name, active := range flags {
		if active {
			enabled = append(enabled, name)
		}
	}
	slices.Sort(enabled)
	metadata := ClientMetadata{GoModuleVersion: buildversion.ModuleVersion(info), Capabilities: enabled}
	// Host-provided build labels are optional. Avoid printing arbitrary manifest
	// text in the console or treating an invalid digest as a verified identity.
	if len(m.SDKVersion) <= 256 && semver.IsValid("v"+m.SDKVersion) {
		metadata.SDKVersion = m.SDKVersion
	}
	if len(m.SDKFingerprint) == sha256.Size*2 {
		if _, err := hex.DecodeString(m.SDKFingerprint); err == nil {
			metadata.SDKFingerprint = m.SDKFingerprint
		}
	}
	return metadata
}

func appendUniqueMigrations(names []string, extra []db.Migration) []string {
	for _, m := range extra {
		if m.Name != "" && !slices.Contains(names, m.Name) {
			names = append(names, m.Name)
		}
	}
	return names
}
