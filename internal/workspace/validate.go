package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gratiflow/flint-go/resource"
)

type display struct {
	Density  string `json:"density,omitempty"`
	TextSize string `json:"textSize,omitempty"`
}

type grid struct {
	NarrowMode string               `json:"narrowMode,omitempty"`
	Layout     *resource.GridLayout `json:"layout,omitempty"`
	Views      []resource.GridView  `json:"views,omitempty"`
	Active     string               `json:"active,omitempty"`
	DefaultID  string               `json:"defaultId,omitempty"`
}

const maxPayload = 65535

// ProjectGrid removes filters that are now fixed by the page declaration.
// Apply this on read too, since an older personal view can outlive a change
// to the required filters. Keep the revision for the next conditional save.
func ProjectGrid(ctx context.Context, key string, entry Entry) (Entry, error) {
	policy, ok := ctx.Value(enabledKey{}).(gridPolicy)
	name, gridKey := strings.CutPrefix(key, GridPrefix)
	if !ok || !gridKey || policy.locked == nil {
		return entry, nil
	}
	locked := policy.locked(name)
	if locked == nil {
		return entry, nil
	}
	var data grid
	if err := json.Unmarshal(entry.Value, &data); err != nil {
		return Entry{}, err
	}
	for _, view := range data.Views {
		for filter := range view.Filters {
			if locked(filter) {
				delete(view.Filters, filter)
			}
		}
	}
	value, err := json.Marshal(data)
	return Entry{Value: value, Revision: entry.Revision}, err
}

// Normalize persists the typed representation consumed by both clients. The
// JSON decoder also accepts aliases such as "ID" and null scalar values.
func Normalize(key string, input Entry) (Entry, bool) {
	if key == DashboardKey {
		d, err := decodeDashboard(input)
		if err != nil {
			return Entry{}, false
		}
		entry, err := d.entry(input.Revision)
		return entry, err == nil
	}
	if !validEntry(input) {
		return Entry{}, false
	}
	switch key {
	case NavigationKey:
		return normalize(input, validNavigation)
	case DisplayKey:
		return normalize(input, func(prefs display) bool {
			return validDensity(prefs.Density) && slices.Contains([]string{"", "small", "standard", "large"}, prefs.TextSize)
		})
	default:
		name, ok := strings.CutPrefix(key, GridPrefix)
		if !ok || name == "" || len(name) > 255 {
			return Entry{}, false
		}
		return normalize(input, validGrid)
	}
}

func validEntry(input Entry) bool {
	rev, err := strconv.ParseUint(input.Revision, 10, 63)
	return err == nil && rev < 1<<63-1 && len(input.Value) <= maxPayload &&
		bytes.HasPrefix(bytes.TrimSpace(input.Value), []byte("{"))
}

func normalize[T any](input Entry, valid func(T) bool) (Entry, bool) {
	var value T
	d := json.NewDecoder(bytes.NewReader(input.Value))
	d.DisallowUnknownFields()
	if d.Decode(&value) != nil || !valid(value) {
		return Entry{}, false
	}
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxPayload {
		return Entry{}, false
	}
	return Entry{Value: data, Revision: input.Revision}, true
}

func validGrid(settings grid) bool {
	if !slices.Contains([]string{"", "table", "summary"}, settings.NarrowMode) ||
		len(settings.Views) > 32 || !validLayout(settings.Layout) {
		return false
	}
	seen := make(map[string]bool)
	names := make(map[string]bool)
	for _, view := range settings.Views {
		suffix, personal := strings.CutPrefix(view.ID, "user:")
		name := strings.ToLower(strings.TrimSpace(view.Name))
		if !personal || !ValidKey(suffix) || seen[view.ID] || len(view.ID) > 80 ||
			name == "" || names[name] || utf8.RuneCountInString(view.Name) > 80 || len(view.Names) != 0 ||
			len(view.Filters) > 128 || view.PageSize < 0 || !validLayout(view.Layout) {
			return false
		}
		seen[view.ID] = true
		names[name] = true
	}
	return true
}

func validDensity(s string) bool {
	return slices.Contains([]string{"", "compact", "standard", "spacious"}, s)
}

func validLayout(layout *resource.GridLayout) bool {
	if layout == nil {
		return true
	}
	if !validDensity(layout.Density) || len(layout.Columns) > 512 {
		return false
	}
	seen := make(map[string]bool)
	for _, c := range layout.Columns {
		if c.Key == "" || seen[c.Key] || len(c.Key) > 256 || !slices.Contains([]string{"", "left", "right"}, c.Pin) ||
			(c.Width != 0 && (c.Width < 64 || c.Width > 960)) {
			return false
		}
		seen[c.Key] = true
	}
	return true
}
