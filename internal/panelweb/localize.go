package panelweb

import (
	"context"
	"maps"
	"slices"
	"strings"

	"go.laravel.com/lang"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/resource"
)

func safeLangLocale(ctx context.Context) (language string) {
	if ctx == nil {
		return ""
	}
	defer func() {
		if recover() != nil {
			language = ""
		}
	}()
	return lang.Locale(ctx)
}

func safeLangGet(ctx context.Context, text string) (translated string) {
	if ctx == nil || text == "" {
		return text
	}
	defer func() {
		if recover() != nil {
			translated = text
		}
	}()
	return lang.Get(ctx, text)
}

type localeOptionsKey struct{}

// WithLocaleOptions binds the panel's normalized options before admission.
func WithLocaleOptions(ctx context.Context, options locale.Options) context.Context {
	return context.WithValue(ctx, localeOptionsKey{}, options)
}

// LocaleOptions returns the read-only settings of the current panel.
func LocaleOptions(ctx context.Context) locale.Options {
	options, _ := ctx.Value(localeOptionsKey{}).(locale.Options)
	return options
}

// TranslateMessage reports whether the panel or Laravel supplied a translation.
// Callers own the built-in fallback for their particular screen.
func TranslateMessage(ctx context.Context, language, text string) (string, bool) {
	return lookupMessage(ctx, language, text)
}

// TranslateText prefers the element's own translation, then the panel dictionary,
// then Laravel's structured keys and the English source text.
func TranslateText(ctx context.Context, fallback string, explicit map[string]string, structuredKeys ...string) string {
	return translateForLocale(ctx, ContextLocale(ctx), fallback, explicit, structuredKeys...)
}

func translateForLocale(
	ctx context.Context, language, fallback string, explicit map[string]string, structuredKeys ...string,
) string {
	if len(explicit) > 0 {
		if translated := explicit[language]; translated != "" {
			return translated
		}
		if base := locale.Base(language); base != "" && base != language {
			if translated := explicit[base]; translated != "" {
				return translated
			}
		}
	}
	if translated, found := lookupMessage(ctx, language, fallback, structuredKeys...); found {
		return translated
	}
	return fallback
}

func lookupMessage(ctx context.Context, language, fallback string, structuredKeys ...string) (string, bool) {
	if ctx == nil {
		return "", false
	}
	messages := LocaleOptions(ctx).Messages
	if len(messages) > 0 && fallback != "" {
		if translated := messages[strings.ToLower(language)][fallback]; translated != "" {
			return translated, true
		}
		if translated := messages[locale.Base(language)][fallback]; translated != "" {
			return translated, true
		}
	}
	lookupCtx := ctx
	if language != "" {
		lookupCtx = lang.WithLocale(ctx, language)
	}
	for _, key := range structuredKeys {
		if key == "" {
			continue
		}
		if translated := safeLangGet(lookupCtx, key); translated != "" && translated != key {
			return translated, true
		}
	}
	if fallback != "" {
		if translated := safeLangGet(lookupCtx, fallback); translated != "" && translated != fallback {
			return translated, true
		}
	}
	return "", false
}

// ResolveLabels returns explicit merged with native Laravel lang translations
// for the active request locale and any supported panel locales.
func ResolveLabels(ctx context.Context, fallback string, explicit map[string]string, structuredKeys ...string) map[string]string {
	languages := localizationTargets(ctx)
	if len(languages) == 0 {
		return explicit
	}
	var out map[string]string
	for _, language := range languages {
		if hasExplicitTranslation(explicit, language) {
			continue
		}
		translated, found := lookupMessage(ctx, language, fallback, structuredKeys...)
		if !found {
			continue
		}
		if out == nil {
			out = maps.Clone(explicit)
			if out == nil {
				out = make(map[string]string, len(languages))
			}
		}
		out[language] = translated
	}
	if out == nil {
		return explicit
	}
	return out
}

func localizationTargets(ctx context.Context) []string {
	active := ContextLocale(ctx)
	supported := SupportedLocales(ctx)
	if len(supported) == 0 && ctx != nil {
		for _, spec := range LocaleOptions(ctx).Supported {
			supported = append(supported, spec.Code)
		}
	}
	if len(supported) == 0 {
		if active == "" {
			return nil
		}
		return []string{active}
	}
	out := make([]string, 0, len(supported)+1)
	if active != "" {
		out = append(out, active)
	}
	for _, code := range supported {
		if code != "" && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	return out
}

func hasExplicitTranslation(explicit map[string]string, language string) bool {
	if len(explicit) == 0 {
		return false
	}
	if explicit[language] != "" {
		return true
	}
	base := locale.Base(language)
	return base != "" && explicit[base] != ""
}

// DisplayLabels keeps the translated scalar for older clients. A missing
// translation must still allow the SDK to look up the original text.
func DisplayLabels(
	ctx context.Context, source string, explicit map[string]string, key string,
) (string, map[string]string, string) {
	labels := ResolveLabels(ctx, source, explicit, key)
	current := TranslateText(ctx, source, labels, key)
	if current == source {
		return current, labels, ""
	}
	return current, labels, source
}

// LocalizeDescriptor enriches a compiled resource descriptor with native
// Laravel lang translations for the active context locale.
func LocalizeDescriptor(ctx context.Context, desc resource.Descriptor) resource.Descriptor {
	if ctx == nil {
		return desc
	}
	prefix := "flint.resources." + desc.Key
	desc.Titles = ResolveLabels(ctx, desc.Title, desc.Titles, prefix+".title")

	if len(desc.Fields) > 0 {
		fields := slices.Clone(desc.Fields)
		for i := range fields {
			f := fields[i]
			fieldPrefix := prefix + ".fields." + f.Key
			f.Labels = ResolveLabels(ctx, f.Label, f.Labels, fieldPrefix)
			if len(f.Badges) > 0 {
				badges := maps.Clone(f.Badges)
				for k, badge := range badges {
					badge.Labels = ResolveLabels(ctx, badge.Label, badge.Labels, fieldPrefix+".badges."+k)
					badges[k] = badge
				}
				f.Badges = badges
			}
			if len(f.PivotFields) > 0 {
				f.PivotFields = LocalizeFields(ctx, fieldPrefix+".pivot", f.PivotFields)
			}
			if f.JSONRepeater != nil && len(f.JSONRepeater.Fields) > 0 {
				rep := *f.JSONRepeater
				rep.Fields = LocalizeFields(ctx, fieldPrefix+".fields", rep.Fields)
				f.JSONRepeater = &rep
			}
			if f.JSONObject != nil && len(f.JSONObject.Fields) > 0 {
				obj := *f.JSONObject
				obj.Fields = LocalizeFields(ctx, fieldPrefix+".fields", obj.Fields)
				f.JSONObject = &obj
			}
			fields[i] = f
		}
		desc.Fields = fields
	}

	if len(desc.Filters) > 0 {
		filters := slices.Clone(desc.Filters)
		for i := range filters {
			fl := filters[i]
			filterPrefix := prefix + ".filters." + fl.Key
			fl.Labels = ResolveLabels(ctx, fl.Label, fl.Labels, filterPrefix, prefix+".fields."+fl.Key)
			// Static choices are localized in the private list projection.
			filters[i] = fl
		}
		desc.Filters = filters
	}

	if desc.Presentation != nil {
		p := *desc.Presentation
		p.Tabs = localizeFormTabs(ctx, prefix, p.Tabs)
		p.ViewLayout = localizeFormLayout(ctx, prefix, p.ViewLayout)
		p.CreateLayout = localizeFormLayout(ctx, prefix, p.CreateLayout)
		p.EditLayout = localizeFormLayout(ctx, prefix, p.EditLayout)
		desc.Presentation = &p
	}

	return desc
}

func localizeFormLayout(ctx context.Context, prefix string, layout *resource.FormLayout) *resource.FormLayout {
	if layout == nil {
		return nil
	}
	copied := *layout
	copied.Tabs = localizeFormTabs(ctx, prefix, copied.Tabs)
	return &copied
}

func localizeFormTabs(ctx context.Context, prefix string, tabs []resource.FormTab) []resource.FormTab {
	if len(tabs) == 0 {
		return tabs
	}
	out := slices.Clone(tabs)
	for i := range out {
		tab := out[i]
		tab.Titles = ResolveLabels(ctx, tab.Title, tab.Titles, prefix+".tabs."+tab.Key)
		if len(tab.Sections) > 0 {
			sections := slices.Clone(tab.Sections)
			for j := range sections {
				sec := sections[j]
				key := sec.Key
				if key == "" {
					key = strings.ToLower(strings.ReplaceAll(sec.Title, " ", "_"))
				}
				sec.Titles = ResolveLabels(ctx, sec.Title, sec.Titles, prefix+".sections."+key)
				sections[j] = sec
			}
			tab.Sections = sections
		}
		out[i] = tab
	}
	return out
}

// LocalizeFields enriches a standalone field slice (such as pivot fields)
// with native Laravel lang translations for the active context locale.
func LocalizeFields(ctx context.Context, prefix string, in []resource.Field) []resource.Field {
	if ctx == nil || len(in) == 0 {
		return in
	}
	out := slices.Clone(in)
	for i := range out {
		f := out[i]
		f.Labels = ResolveLabels(ctx, f.Label, f.Labels, prefix+"."+f.Key)
		out[i] = f
	}
	return out
}

// LocalizeNavigation enriches authorized destinations before the registry
// copies them to the sidebar, search, groups, breadcrumbs and back links.
func LocalizeNavigation(ctx context.Context, items map[string]NavigationItem) {
	for id, item := range items {
		keys := []string{"flint.nav." + id}
		if resKey, ok := strings.CutPrefix(id, "resource."); ok {
			keys = append(keys, "flint.resources."+resKey+".title")
		}
		item.Titles = ResolveLabels(ctx, item.Title, item.Titles, keys...)
		items[id] = item
	}
}
