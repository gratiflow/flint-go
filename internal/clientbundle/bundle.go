// Package clientbundle validates embedded and host-provided Flint clients.
package clientbundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const Contract = 9

type Manifest struct {
	LazyDetail            bool            `json:"lazyDetail,omitempty"`
	IndependentSections   bool            `json:"independentSections,omitempty"`
	RelationForms         bool            `json:"relationForms,omitempty"`
	HTMLEditor            bool            `json:"htmlEditor,omitempty"`
	TreePicker            bool            `json:"treePicker,omitempty"`
	GalleryEditor         bool            `json:"galleryEditor,omitempty"`
	SlugEditor            bool            `json:"slugEditor,omitempty"`
	ActionEffects         bool            `json:"actionEffects,omitempty"`
	TableSummaries        bool            `json:"tableSummaries,omitempty"`
	SoftDeleteModes       bool            `json:"softDeleteModes,omitempty"`
	MorphToSelect         bool            `json:"morphToSelect,omitempty"`
	FullPageView          bool            `json:"fullPageView,omitempty"`
	RichTextLinks         bool            `json:"richTextLinks,omitempty"`
	ScaledNumericFields   bool            `json:"scaledNumericFields,omitempty"`
	PasswordField         bool            `json:"passwordField,omitempty"`
	JSONObjectField       bool            `json:"jsonObjectField,omitempty"`
	RowClick              bool            `json:"rowClick,omitempty"`
	CollectionActions     bool            `json:"collectionActions,omitempty"`
	CollectionActionPlans bool            `json:"collectionActionPlans,omitempty"`
	ActionFormState       bool            `json:"actionFormState,omitempty"`
	DashboardTables       bool            `json:"dashboardTables,omitempty"`
	MediaPreview          bool            `json:"mediaPreview,omitempty"`
	LogoutChoice          bool            `json:"logoutChoice,omitempty"`
	Client                panelweb.Client `json:"client"`
	Contract              int             `json:"contract"`
	Components            []string        `json:"components"`
	Pages                 []string        `json:"pages"`
	Slots                 []string        `json:"slots"`
	// Independent administrators require the confirmation and token directory controls.
	IndependentAPITokens bool `json:"independentApiTokens,omitempty"`
	// Older operations pages only support native rows.
	ExternalOperations bool `json:"externalOperations,omitempty"`
	// Older contract-9 builds predate the per-file inventory.
	AssetHashes map[string]string `json:"assetHashes,omitempty"`
	// Optional build metadata for diagnostics. Never used for authorization.
	SDKVersion     string                       `json:"sdkVersion,omitempty"`
	SDKFingerprint string                       `json:"sdkFingerprint,omitempty"`
	Extensions     []string                     `json:"extensions,omitempty"`
	Owners         map[string]map[string]string `json:"owners,omitempty"`
}

type Bundle struct {
	Manifest
	Files   fs.FS
	Version string
	DevHMR  bool
}

// Dev constructs a local-only bundle for APP_ENV=local when Vite HMR is actively
// serving from a live dev server hot file. Production never calls Dev.
func Dev(client panelweb.Client) Bundle {
	return Bundle{
		Manifest: Manifest{
			Client:                client,
			Contract:              Contract,
			LazyDetail:            true,
			IndependentSections:   true,
			RelationForms:         true,
			HTMLEditor:            true,
			TreePicker:            true,
			GalleryEditor:         true,
			SlugEditor:            true,
			ActionEffects:         true,
			TableSummaries:        true,
			SoftDeleteModes:       true,
			MorphToSelect:         true,
			FullPageView:          true,
			RichTextLinks:         true,
			ScaledNumericFields:   true,
			PasswordField:         true,
			JSONObjectField:       true,
			RowClick:              true,
			CollectionActions:     true,
			CollectionActionPlans: true,
			ActionFormState:       true,
			DashboardTables:       true,
			MediaPreview:          true,
			LogoutChoice:          true,

			IndependentAPITokens: true,
			ExternalOperations:   true,
		},
		Version: "flint:dev:" + string(client),
		DevHMR:  true,
	}
}

func Supported(client panelweb.Client) bool {
	return client == panelweb.React || client == panelweb.Vue
}

func Load(client panelweb.Client, files fs.FS) (Bundle, error) {
	if !Supported(client) {
		return Bundle{}, fmt.Errorf("flint: unknown client %q", client)
	}

	if files == nil {
		return Bundle{}, fmt.Errorf(
			"flint: missing client assets for %q; set Config.ClientFS to github.com/gratiflow/flint-go-assets/%s.FS() or os.DirFS(...)",
			client, client,
		)
	}

	manifest, err := InspectManifest(files, client)
	if err != nil {
		return Bundle{}, err
	}

	fingerprint, err := fingerprintAssets(files, manifest.AssetHashes)
	if err != nil {
		return Bundle{}, fmt.Errorf("flint: fingerprint client assets: %w", err)
	}

	return Bundle{Manifest: manifest, Files: files, Version: "flint:" + string(client) + ":" + fingerprint}, nil
}

func InspectManifest(files fs.FS, client panelweb.Client) (Manifest, error) {
	data, err := fs.ReadFile(files, "flint-manifest.json")
	if err != nil {
		return Manifest{}, fmt.Errorf("flint: read %s client manifest: %w", client, err)
	}

	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("flint: decode client manifest: %w", err)
	}

	if manifest.Client != client || manifest.Contract != Contract {
		return Manifest{}, fmt.Errorf(
			"flint: expected %s client contract %d, got %q contract %d. Rebuild the client with the bundled SDK",
			client, Contract, manifest.Client, manifest.Contract)
	}

	if err := validateManifestIDs(manifest); err != nil {
		return Manifest{}, err
	}

	for _, name := range []string{"app.js", "style.css"} {
		if manifest.AssetHashes != nil && manifest.AssetHashes[name] == "" {
			return Manifest{}, fmt.Errorf("flint: missing %s hash in the client manifest", name)
		}
		info, err := fs.Stat(files, name)
		if err != nil {
			return Manifest{}, fmt.Errorf("flint: missing client asset %s: %w", name, err)
		}

		if !info.Mode().IsRegular() || info.Size() == 0 {
			return Manifest{}, fmt.Errorf("flint: empty or invalid client asset %s", name)
		}
	}

	return manifest, nil
}

func validateManifestIDs(manifest Manifest) error {
	for _, category := range []struct {
		name string
		ids  []string
	}{
		{name: "field component", ids: manifest.Components},
		{name: "page", ids: manifest.Pages},
		{name: "slot component", ids: manifest.Slots},
	} {
		seen := make(map[string]bool, len(category.ids))
		for _, id := range category.ids {
			if id == "" || seen[id] {
				return fmt.Errorf("flint: invalid or duplicate %s %q in the client manifest", category.name, id)
			}
			seen[id] = true
		}
	}

	return nil
}

// Requirements associates each required component with its declaring module.
type Requirements struct {
	Pages, Slots, Settings, Widgets map[string]string
	DashboardTables                 bool
}

func (b Bundle) Check(req Requirements) error {
	if b.DevHMR {
		return nil
	}
	if req.DashboardTables && !b.DashboardTables {
		return errors.New(
			"flint: dashboard.Table widgets require dashboardTables capability in the selected client. " +
				"Rebuild the client with the bundled SDK",
		)
	}
	for _, page := range slices.Sorted(maps.Keys(req.Pages)) {
		if err := b.RequirePages(req.Pages[page], page); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(req.Slots)) {
		if !slices.Contains(b.Slots, id) {
			return missingRegistration(req.Slots[id], "slot component", id, "slots")
		}
	}
	for _, id := range slices.Sorted(maps.Keys(req.Settings)) {
		if !slices.Contains(b.Slots, id) {
			return missingRegistration(req.Settings[id], "settings component", id, "slots")
		}
	}
	for _, id := range slices.Sorted(maps.Keys(req.Widgets)) {
		if !slices.Contains(b.Slots, id) {
			return missingRegistration(req.Widgets[id], "custom widget component", id, "slots")
		}
	}

	return nil
}

// RequirePages checks a module's pages in declaration order.
func (b Bundle) RequirePages(owner string, pages ...string) error {
	if b.DevHMR {
		return nil
	}
	for _, page := range pages {
		if slices.Contains(b.Pages, page) {
			continue
		}
		if strings.HasPrefix(page, "Flint/") {
			return fmt.Errorf("%s requires page %q in the selected client. "+
				"Check the SDK version and built-in pages in flintBuild, then rebuild the client", owner, page)
		}
		return missingRegistration(owner, "page", page, "pagesDir or pages")
	}
	return nil
}

func missingRegistration(owner, kind, id, registry string) error {
	return fmt.Errorf("%s requires %s %q in the selected client. Configure %s in flintBuild and rebuild the client",
		owner, kind, id, registry)
}

// Check the inventory during the existing version pass. Walk the actual
// filesystem, without opening any paths supplied by the manifest.
func fingerprintAssets(files fs.FS, expected map[string]string) (string, error) {
	pending := maps.Clone(expected)
	digest := sha256.New()
	err := fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		if !entry.Type().IsRegular() {
			return fmt.Errorf("client asset %q is not a regular file", path)
		}

		file, err := files.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()

		content := sha256.New()
		if _, err := io.Copy(content, file); err != nil {
			return err
		}

		hash := hex.EncodeToString(content.Sum(nil))
		if want, ok := pending[path]; ok {
			if hash != want {
				return fmt.Errorf("client asset %q differs from its manifest SHA-256. Rebuild and deploy the entire client", path)
			}
			delete(pending, path)
		}
		_, err = fmt.Fprintf(digest, "%s\x00%s", path, hash)

		return err
	})
	if err != nil {
		return "", err
	}
	if len(pending) > 0 {
		missing := slices.Sorted(maps.Keys(pending))
		return "", fmt.Errorf("missing client asset %q. Rebuild and deploy the entire client", missing[0])
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (b Bundle) CheckComponents(definition resource.Descriptor) error {
	if b.DevHMR {
		return nil
	}
	for _, comp := range definition.ActionComponents {
		if !slices.Contains(b.Components, comp) {
			return missingRegistration("flint: resource "+definition.Key+" action form", "component", comp, "fields")
		}
	}
	if err := b.CheckCapabilities(definition); err != nil {
		return err
	}
	for _, field := range definition.Fields {
		for _, comp := range []string{field.Component, field.DisplayComponent, field.IndexComponent} {
			if comp != "" && !slices.Contains(b.Components, comp) {
				owner := fmt.Sprintf("flint: resource %s field %s", definition.Key, field.Key)
				return missingRegistration(owner, "component", comp, "fields")
			}
		}
	}
	return nil
}

// CheckCapabilities verifies built-in features independently of host registrations.
func (b Bundle) CheckCapabilities(definition resource.Descriptor) error {
	return b.checkCapabilities(definition, nil)
}

// CollectRequirements uses the same predicates as startup. Collecting must
// continue past missing features so the report includes every requirement.
func CollectRequirements(definition resource.Descriptor, names map[string]bool) {
	_ = (Bundle{}).checkCapabilities(definition, names)
}

type requirements map[string]bool

func (r requirements) missing(name string, installed bool) bool {
	if r == nil {
		return !installed
	}
	r[name] = true
	return false
}

func (b Bundle) checkCapabilities(definition resource.Descriptor, required requirements) error {
	if definition.Presentation != nil && definition.Presentation.View == resource.FullPage &&
		required.missing("fullPageView", b.FullPageView) {
		return fmt.Errorf("flint: resource %s requires full-page record view (fullPageView). Rebuild the client with the bundled SDK",
			definition.Key)
	}
	if definition.Presentation != nil && definition.Presentation.RowClick != resource.RowClickOff &&
		required.missing("rowClick", b.RowClick) {
		return fmt.Errorf("flint: resource %s requires row click navigation/drawer (rowClick). Rebuild the client with the bundled SDK",
			definition.Key)
	}
	if definition.HasActionFormState && required.missing("actionFormState", b.ActionFormState) {
		return fmt.Errorf("flint: resource %s requires action form resolution (actionFormState). "+
			"Rebuild the client with the bundled SDK", definition.Key)
	}
	if definition.HasCollectionPlans && required.missing("collectionActionPlans", b.CollectionActionPlans) {
		return fmt.Errorf("flint: resource %s requires collection action plans (collectionActionPlans). "+
			"Rebuild the client with the bundled SDK", definition.Key)
	}
	if definition.HasCollectionActions && required.missing("collectionActions", b.CollectionActions) {
		return fmt.Errorf("flint: resource %s requires collection actions (collectionActions). Rebuild the client with the bundled SDK",
			definition.Key)
	}
	if definition.Presentation != nil && definition.Presentation.LazyDetail && required.missing("lazyDetail", b.LazyDetail) {
		return fmt.Errorf("flint: resource %s requires lazy detail. Rebuild the client with the bundled SDK", definition.Key)
	}
	if laravelmodel.HasIndependentSections(definition.Presentation) &&
		required.missing("independentSections", b.IndependentSections) {
		return fmt.Errorf("flint: resource %s requires independent sections. Rebuild the client with the bundled SDK", definition.Key)
	}
	many := slices.ContainsFunc(definition.Fields, func(f resource.Field) bool { return f.RelationMany })
	if (definition.Snapshot || many) && required.missing("relationForms", b.RelationForms) {
		return fmt.Errorf("flint: resource %s requires relation forms. Rebuild the client with the bundled SDK", definition.Key)
	}
	// Sections refer to these same compiled fields by key, including fields
	// that are only editable inside an independently saved section.
	for _, field := range definition.Fields {
		if err := b.checkFieldCapability(definition.Key, field, required); err != nil {
			return err
		}
	}
	return nil
}

func (b Bundle) checkFieldCapability(resourceKey string, field resource.Field, required requirements) error {
	if field.Component != "" {
		return nil
	}
	editable := field.Create || field.Update
	switch {
	case editable && field.Slug != nil && required.missing("slugEditor", b.SlugEditor):
		return fmt.Errorf("flint: resource %s field %s requires the Slug editor (slugEditor). "+
			"Refresh the SDK with `go run github.com/gratiflow/flint-go/cmd/flint-ui -client %s`, "+
			"update the lockfile and rebuild the client",
			resourceKey, field.Key, b.Client)
	case editable && field.Kind == resource.HTML && required.missing("htmlEditor", b.HTMLEditor):
		return fmt.Errorf("flint: resource %s field %s requires the HTML editor. Rebuild the client with the bundled SDK",
			resourceKey, field.Key)
	case editable && field.Tree != nil && required.missing("treePicker", b.TreePicker):
		return fmt.Errorf("flint: resource %s field %s requires the tree picker. Rebuild the client with the bundled SDK",
			resourceKey, field.Key)
	case field.Gallery != nil && required.missing("galleryEditor", b.GalleryEditor):
		return fmt.Errorf("flint: resource %s field %s requires the gallery editor. Rebuild the client with the bundled SDK",
			resourceKey, field.Key)
	case isScaledNumericField(field) && required.missing("scaledNumericFields", b.ScaledNumericFields):
		return fmt.Errorf(
			"flint: resource %s field %s requires scaled/currency numeric formatting (scaledNumericFields). "+
				"Rebuild the client with the bundled SDK",
			resourceKey, field.Key)
	case field.Kind == resource.Password && required.missing("passwordField", b.PasswordField):
		return fmt.Errorf(
			"flint: resource %s field %s requires password field support (passwordField). "+
				"Rebuild the client with the bundled SDK",
			resourceKey, field.Key)
	case field.JSONObject != nil && required.missing("jsonObjectField", b.JSONObjectField):
		return fmt.Errorf(
			"flint: resource %s field %s requires JSONObject field support (jsonObjectField). "+
				"Rebuild the client with the bundled SDK",
			resourceKey, field.Key)
	case field.Upload != nil && (field.Upload.Preview == "pdf" || field.Upload.Preview == "audio") &&
		required.missing("mediaPreview", b.MediaPreview):
		return fmt.Errorf(
			"flint: resource %s field %s requires media preview support (mediaPreview). "+
				"Rebuild the client with the bundled SDK",
			resourceKey, field.Key)
	}
	return nil
}

func isScaledNumericField(field resource.Field) bool {
	return field.MoneyInput || field.ScaleDecimals > 0 || field.CurrencyColumn != "" ||
		field.Format == resource.Bytes || field.Format == resource.DurationMs
}

func MustSub(files fs.FS, path string) fs.FS {
	sub, err := fs.Sub(files, path)
	if err != nil {
		panic(err)
	}

	return sub
}
