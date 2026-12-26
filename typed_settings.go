package flint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const (
	typedSettingsPageComponent = "Flint/Settings/Typed"
	typedSettingsTableSuffix   = "typed_settings"
	typedSettingsRevisionKey   = "revision"
	typedSettingsErrorsKey     = "errors"
	formErrorKey               = "_form"
	fieldRequiredMessage       = "This field is required."
)

// ErrSettingsConflict indicates that a typed settings document was modified concurrently.
var ErrSettingsConflict = errors.New("flint: settings changed since you opened this page")

// TypedSettingsConfig configures a declarative typed settings page under SettingProject.
// Provide either Load/Save callbacks or a StorageKey backed by Flint's built-in
// revisioned JSON settings table.
type TypedSettingsConfig[Obj any] struct {
	ID          string
	Path        string
	Title       string
	Titles      map[string]string
	Description string
	Order       int
	Permission  string
	Authorize   func(*web.Request) error
	Fields      []Field
	// StorageKey selects Flint's built-in revisioned JSON table when Load/Save are omitted.
	StorageKey string
	// Defaults returns initial values when StorageKey has not been saved yet.
	Defaults func() Obj
	Load     func(context.Context) (Obj, int64, error)
	Save     func(context.Context, Obj, int64) (int64, error)
}

// TypedSettingsPage creates a module that registers a typed project settings page
// reusing Flint's standard field renderers (including Password with keep-on-blank)
// and optimistic revision checks.
func TypedSettingsPage[Obj any](cfg TypedSettingsConfig[Obj]) Module {
	moduleID := strings.TrimSpace(cfg.ID)
	if moduleID == "" {
		moduleID = "flint.settings.typed"
	}
	path := strings.TrimSpace(cfg.Path)
	if path == "" {
		path = "/settings/" + strings.TrimPrefix(moduleID, "flint.settings.")
	}
	fields := slices.Clone(cfg.Fields)
	for i := range fields {
		fields[i].Create = true
		fields[i].Update = true
	}
	loadFn, saveFn := cfg.Load, cfg.Save
	var migrations []db.Migration
	if loadFn == nil && saveFn == nil && strings.TrimSpace(cfg.StorageKey) != "" {
		key := strings.TrimSpace(cfg.StorageKey)
		migrations = []db.Migration{typedSettingsMigration()}
		loadFn = func(ctx context.Context) (Obj, int64, error) {
			return loadStoredTypedSettings(ctx, key, cfg.Defaults)
		}
		saveFn = func(ctx context.Context, value Obj, expectedRev int64) (int64, error) {
			return saveStoredTypedSettings(ctx, key, value, expectedRev)
		}
	}

	readHandler := typedSettingsReadHandler(moduleID, path, cfg, fields, loadFn)
	writeHandler := typedSettingsWriteHandler(fields, loadFn, saveFn)

	order := cfg.Order
	if order == 0 {
		order = 50
	}
	return Module{
		ID:         moduleID,
		Requires:   []string{panelweb.SettingsID},
		Pages:      []string{typedSettingsPageComponent},
		Migrations: migrations,
		Routes: []panelweb.Route{
			(panelweb.Route{
				Method:       http.MethodGet,
				ReadOnlyView: true,
				Path:         path,
				Page:         typedSettingsPageComponent,
				Permission:   cfg.Permission,
				Authorize:    cfg.Authorize,
				Handler:      readHandler,
			}).WithNavigation(panelweb.Navigation{
				ID:     moduleID,
				Parent: panelweb.SettingsID,
				Hidden: true,
				Title:  cfg.Title,
				Titles: cfg.Titles,
			}),
			{
				Method:      http.MethodPost,
				Path:        path,
				Destination: moduleID,
				Permission:  cfg.Permission,
				Authorize:   cfg.Authorize,
				Handler:     writeHandler,
			},
		},
		Settings: []panelweb.Setting{{
			ID:           moduleID,
			Group:        panelweb.SettingProject,
			Title:        cfg.Title,
			Titles:       cfg.Titles,
			Order:        order,
			URL:          path,
			SettingsPage: true,
			Authorize:    cfg.Authorize,
		}},
		Validate: func() error {
			return validateTypedSettingsConfig[Obj](moduleID, cfg.Title, loadFn, saveFn)
		},
	}
}

func validateTypedSettingsConfig[Obj any](
	moduleID, title string,
	loadFn func(context.Context) (Obj, int64, error),
	saveFn func(context.Context, Obj, int64) (int64, error),
) error {
	if strings.TrimSpace(title) == "" {
		return fmt.Errorf("flint: typed settings %q requires a title", moduleID)
	}
	if loadFn == nil || saveFn == nil {
		return fmt.Errorf("flint: typed settings %q requires Load/Save callbacks or StorageKey", moduleID)
	}
	if reflect.TypeFor[Obj]().Kind() != reflect.Struct {
		return fmt.Errorf("flint: typed settings %q requires a struct type", moduleID)
	}
	return nil
}

func typedSettingsReadHandler[Obj any](
	moduleID, path string,
	cfg TypedSettingsConfig[Obj],
	fields []Field,
	loadFn func(context.Context) (Obj, int64, error),
) func(*web.Request) *web.Response {
	return func(r *web.Request) *web.Response {
		current, rev, err := loadFn(r.Context())
		if err != nil {
			return web.Fail(err)
		}
		values, savedSecrets := projectTypedSettings(current, fields)
		choices := make(map[string][]resource.Choice)
		for _, f := range fields {
			if len(f.Options) > 0 {
				choices[f.Key] = slices.Clone(f.Options)
			}
		}
		url := panelweb.URL(panelweb.BasePath(r.Context()), path)
		props := inertia.Props{
			"settings": map[string]any{
				"id":                     moduleID,
				"title":                  cfg.Title,
				"titles":                 cfg.Titles,
				"description":            cfg.Description,
				"url":                    url,
				"saveUrl":                panelweb.MutationURL(r.Context(), url),
				typedSettingsRevisionKey: strconv.FormatInt(rev, 10),
				"fields":                 fields,
				"values":                 values,
				"choices":                choices,
				"hasSavedValues":         savedSecrets,
			},
		}
		return inertia.Render(typedSettingsPageComponent, props)
	}
}

func typedSettingsWriteHandler[Obj any](
	fields []Field,
	loadFn func(context.Context) (Obj, int64, error),
	saveFn func(context.Context, Obj, int64) (int64, error),
) func(*web.Request) *web.Response {
	return func(r *web.Request) *web.Response {
		if !accesscheck.AllowsMutation(r.Context()) {
			return panelweb.PanelRejection(r, http.StatusForbidden, "Access denied.")
		}
		payload, invalid := panelweb.ReadJSON[struct {
			Revision string                     `json:"revision"`
			Values   map[string]json.RawMessage `json:"values"`
		}](r)
		if invalid != nil {
			return invalid
		}
		expectedRev, err := strconv.ParseInt(payload.Revision, 10, 64)
		if err != nil || expectedRev < 0 {
			return panelweb.CodedResponseError(r, http.StatusBadRequest, "invalid_request", "Invalid settings revision.")
		}
		current, _, err := loadFn(r.Context())
		if err != nil {
			return web.Fail(err)
		}
		updated, validationErrs := applyTypedSettings(current, fields, payload.Values)
		if len(validationErrs) > 0 {
			return web.JSON(map[string]any{typedSettingsErrorsKey: validationErrs}).WithStatus(http.StatusUnprocessableEntity)
		}
		nextRev, err := saveFn(r.Context(), updated, expectedRev)
		if errors.Is(err, ErrSettingsConflict) {
			return panelweb.CodedResponseError(r, http.StatusConflict, "record_changed", "Settings changed since you opened this page.")
		}
		if err != nil {
			var ve *resource.ValidationError
			if errors.As(err, &ve) {
				return web.JSON(map[string]any{typedSettingsErrorsKey: ve.Fields}).WithStatus(http.StatusUnprocessableEntity)
			}
			return web.Fail(err)
		}
		values, savedSecrets := projectTypedSettings(updated, fields)
		return web.JSON(map[string]any{
			typedSettingsRevisionKey: strconv.FormatInt(nextRev, 10),
			"values":                 values,
			"hasSavedValues":         savedSecrets,
			"notification":           panelweb.Notice(r, "success", "Settings saved."),
		})
	}
}

func projectTypedSettings[Obj any](current Obj, fields []Field) (map[string]any, map[string]bool) {
	raw, err := json.Marshal(current)
	if err != nil {
		return map[string]any{}, map[string]bool{}
	}
	var mapped map[string]any
	_ = json.Unmarshal(raw, &mapped)
	values := make(map[string]any, len(fields))
	savedSecrets := make(map[string]bool)
	for _, f := range fields {
		v := mapped[f.Key]
		if f.Kind == resource.Password {
			if s, ok := v.(string); ok && s != "" {
				savedSecrets[f.Key] = true
			}
			values[f.Key] = ""
			continue
		}
		values[f.Key] = v
	}
	return values, savedSecrets
}

func applyTypedSettings[Obj any](current Obj, fields []Field, supplied map[string]json.RawMessage) (Obj, map[string]string) {
	rawCurrent, err := json.Marshal(current)
	if err != nil {
		return current, map[string]string{formErrorKey: "Unable to encode settings."}
	}
	var merged map[string]any
	_ = json.Unmarshal(rawCurrent, &merged)
	if merged == nil {
		merged = make(map[string]any)
	}
	errs := make(map[string]string)
	for _, f := range fields {
		applyTypedSettingField(f, supplied, merged, errs)
	}
	if len(errs) > 0 {
		return current, errs
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return current, map[string]string{formErrorKey: "Unable to encode settings."}
	}
	var out Obj
	if err := json.Unmarshal(encoded, &out); err != nil {
		return current, map[string]string{formErrorKey: "Invalid settings values."}
	}
	return out, nil
}

func applyTypedSettingField(
	f Field,
	supplied map[string]json.RawMessage,
	merged map[string]any,
	errs map[string]string,
) {
	raw, provided := supplied[f.Key]
	trimmed := strings.TrimSpace(string(raw))
	empty := !provided || trimmed == "" || trimmed == "null" || trimmed == `""`
	if f.Kind == resource.Password {
		applyTypedPasswordField(f, raw, empty, merged, errs)
		return
	}
	if empty {
		applyTypedEmptyField(f, provided, merged, errs)
		return
	}
	val, problem := decodeTypedFieldValue(f.Kind, raw)
	if problem != "" {
		errs[f.Key] = problem
		return
	}
	merged[f.Key] = val
}

func applyTypedPasswordField(
	f Field, raw json.RawMessage, empty bool, merged map[string]any, errs map[string]string,
) {
	if empty {
		// Keep-on-blank: preserve existing secret unless blank and required with no saved value.
		existing, _ := merged[f.Key].(string)
		if f.Required && existing == "" {
			errs[f.Key] = fieldRequiredMessage
		}
		return
	}
	var secret string
	if err := json.Unmarshal(raw, &secret); err != nil {
		errs[f.Key] = "Provide a valid text value."
		return
	}
	if secret != "" {
		merged[f.Key] = secret
	}
}

func applyTypedEmptyField(f Field, provided bool, merged map[string]any, errs map[string]string) {
	if f.Required && f.Kind != resource.Boolean {
		errs[f.Key] = fieldRequiredMessage
		return
	}
	if !provided {
		return
	}
	switch f.Kind {
	case resource.Boolean:
		merged[f.Key] = false
	case resource.Integer:
		merged[f.Key] = 0
	default:
		merged[f.Key] = ""
	}
}

func decodeTypedFieldValue(kind string, raw json.RawMessage) (any, string) {
	switch kind {
	case resource.Boolean:
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, "Provide a valid boolean value."
		}
		return b, ""
	case resource.Integer:
		var n int64
		if err := json.Unmarshal(raw, &n); err == nil {
			return n, ""
		}
		var str string
		if sErr := json.Unmarshal(raw, &str); sErr == nil {
			if parsed, pErr := strconv.ParseInt(strings.TrimSpace(str), 10, 64); pErr == nil {
				return parsed, ""
			}
		}
		return nil, "Provide a valid whole number."
	default:
		var val any
		if err := json.Unmarshal(raw, &val); err != nil {
			return nil, "Provide a valid value."
		}
		return val, ""
	}
}

func typedSettingsMigration() db.Migration {
	return db.Migration{
		Name: "2026_12_26_000001_create_flint_typed_settings_table",
		Run: func(ctx context.Context) error {
			tableName := panelstore.Table(ctx, typedSettingsTableSuffix)
			if exists, err := schema.HasTable(ctx, tableName); err != nil || exists {
				return err
			}
			return schema.Create(ctx, tableName, func(table *schema.Blueprint) {
				table.String("key").Length(128).Primary()
				table.Text("payload")
				table.BigInteger("revision").Default(1)
				table.Timestamp("updated_at")
			})
		},
	}
}

type storedTypedSettingsRow struct {
	Key       string    `db:"key"`
	Payload   string    `db:"payload"`
	Revision  int64     `db:"revision"`
	UpdatedAt time.Time `db:"updated_at"`
}

func loadStoredTypedSettings[Obj any](ctx context.Context, key string, defaults func() Obj) (Obj, int64, error) {
	var out Obj
	if defaults != nil {
		out = defaults()
	}
	table := panelstore.Table(ctx, typedSettingsTableSuffix)
	row, err := db.Table(table).On(db.From(ctx).Writer()).WhereEq("key", key).First[storedTypedSettingsRow](ctx)
	if db.IsNotFound(err) {
		return out, 0, nil
	}
	if err != nil {
		return out, 0, err
	}
	if err := json.Unmarshal([]byte(row.Payload), &out); err != nil {
		return out, 0, err
	}
	return out, row.Revision, nil
}

func saveStoredTypedSettings[Obj any](ctx context.Context, key string, value Obj, expectedRev int64) (int64, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return 0, err
	}
	table := panelstore.Table(ctx, typedSettingsTableSuffix)
	now := time.Now().UTC()
	var nextRev int64
	err = db.Transaction(ctx, func(tx context.Context) error {
		q := db.Table(table).On(db.From(tx).Writer())
		if expectedRev == 0 {
			exists, err := q.WhereEq("key", key).Exists(tx)
			if err != nil {
				return err
			}
			if exists {
				return ErrSettingsConflict
			}
			nextRev = 1
			return q.Insert(tx, db.Values{
				"key": key, "payload": string(encoded), "revision": nextRev, "updated_at": now,
			})
		}
		nextRev = expectedRev + 1
		n, err := q.WhereEq("key", key).WhereEq("revision", expectedRev).Update(tx, db.Values{
			"payload": string(encoded), "revision": nextRev, "updated_at": now,
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrSettingsConflict
		}
		return nil
	})
	return nextRev, err
}
