package adminauth

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"

	"go.laravel.com/inertia"
	"go.laravel.com/view"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	GuestPage       = "Flint/Guest"
	attemptQuery    = "attempt"
	guestLogin      = "login"
	guestSetup      = "setup"
	guestInvitation = "invitation"
	guestSecurity   = "security"
)

// GuestDocumentField describes a single input control on a document-boundary guest screen.
type GuestDocumentField struct {
	Name        string
	Label       string
	Hint        string
	Type        string
	Auto        string
	Min         int
	Max         int
	Placeholder string
	Value       string
	Concealed   bool
}

// GuestDocumentForm describes a native POST form on a document-boundary guest screen.
type GuestDocumentForm struct {
	Action    string
	Fields    []GuestDocumentField
	Hidden    map[string]string
	Submit    string
	Operation string
	Variant   string
}

// GuestDocumentLink describes a full-document link on a document-boundary guest screen.
type GuestDocumentLink struct {
	URL    string
	Label  string
	Button bool
}

// GuestDocumentOptions configures a document-boundary Flint/Guest security screen
// used by host two-factor setup, recovery code display, and login challenges.
type GuestDocumentOptions struct {
	Title             string
	Summary           string
	Notice            string
	Message           string
	RetryAfterSeconds int
	Info              string
	QR                template.URL
	Key               string
	Codes             []string
	Forms             []GuestDocumentForm
	Links             []GuestDocumentLink
	Utilities         bool
	Status            int
	PrivateReferrer   bool
	BasePath          string
	TablePrefix       string
	HasAppearance     bool
	Locales           locale.Options
	Language          string
	Mode              string
	ViteTags          template.HTML
}

func guestDocumentLabels(language string) map[string]string {
	labels := make(map[string]string, 6)
	for _, key := range []string{
		"Interface", "Language", "Scan this QR code with your authenticator app.",
		"QR code for your authenticator app", "Enter this setup key in your authenticator and choose a time-based code.",
		"Store these codes privately. Each works once.",
	} {
		labels[key] = Text(language, key)
	}
	return labels
}

// RenderGuestSecurityDocument renders a standalone Flint/Guest document outside
// Inertia page props and browser history so one-time secrets, QR codes and
// recovery codes remain strictly scoped to the current private document.
func RenderGuestSecurityDocument(r *web.Request, opts GuestDocumentOptions) *web.Response {
	if r.Header.Get("X-Inertia") != "" {
		if r.Method == http.MethodGet {
			if r.HasSession() {
				r.Session().Reflash()
			}
			return inertia.Location(r.URL.RequestURI()).
				WithHeader("Vary", "X-Inertia").
				WithHeader("Cache-Control", "private, no-store")
		}
		return web.Abort(http.StatusBadRequest).WithHeader("Cache-Control", "private, no-store")
	}

	status := opts.Status
	if status == 0 {
		status = http.StatusOK
	}
	prefix := opts.TablePrefix
	if prefix == "" {
		prefix = panelstore.DefaultPrefix
	}
	basePath := opts.BasePath
	if basePath == "" {
		basePath = panelweb.BasePath(r.Context())
	}

	ctx := panelstore.WithPrefix(r.Context(), prefix)
	ctx = panelweb.WithBasePath(ctx, basePath)
	presented := guestPresentation(r.WithContext(ctx), opts.HasAppearance, opts.Locales)
	presented = view.Share(presented, "flintBasePath", basePath)
	appearance, _ := presented.Context().Value(authAppearanceKey{}).(authAppearance)
	language := appearance.Locale
	if opts.Language != "" {
		language = opts.Language
	}
	if validGuestMode(opts.Mode) {
		appearance.Mode = opts.Mode
	}

	request := presented.Clone(presented.Context())
	request.Header.Del("X-Inertia")
	canonicalURL := guestHistoryURL(presented.URL, nil, false, appearance.Locales)
	request.RequestURI = canonicalURL
	guest := presented.WithHTTP(request)

	var csrf string
	if guest.HasSession() {
		session := guest.Session()
		csrf = session.Token()
		guest.SetSession(nil)
		defer guest.SetSession(session)
	}

	screen := buildGuestDocumentScreen(language, basePath, appearance, opts)
	doc := guestDocument{
		Screen: guestSecurity, Language: language, Mode: appearance.Mode, Brand: appearance.Name,
		Logo: appearance.LogoURL, LogoLight: appearance.LogoLightURL, LogoDark: appearance.LogoDarkURL,
		Labels: guestDocumentLabels(language),
		View:   screen,
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return web.Fail(err)
	}
	referrer := "strict-origin"
	if opts.PrivateReferrer {
		referrer = "no-referrer"
	}
	mw := inertia.Middleware{RootView: "flint::app"}
	res := mw.Handle(guest, func(req *web.Request) *web.Response {
		inertia.WithoutSSR(req)
		inertia.ViewData(req, "locale", language)
		inertia.ViewData(req, "palette", appearance.Palette)
		inertia.ViewData(req, "mode", appearance.Mode)
		inertia.ViewData(req, "brandName", Text(language, opts.Title)+" · "+appearance.Name)
		inertia.ViewData(req, "documentURL", canonicalURL)
		inertia.ViewData(req, "documentCSRF", csrf)
		inertia.ViewData(req, "documentStyle", appearance.Style)
		inertia.ViewData(req, "documentReferrer", referrer)
		inertia.ViewData(req, "documentData", template.JS(encoded)) // #nosec G203 -- JSON escapes script terminators.
		if opts.ViteTags != "" {
			inertia.ViewData(req, "viteTags", opts.ViteTags)
		}
		return web.Handler(func(*web.Request) *web.Response {
			return inertia.Render(GuestPage).WithStatus(status)
		}).Respond(req)
	}).WithHeader("Cache-Control", "private, no-store").WithHeader("Referrer-Policy", referrer)
	if opts.Utilities {
		return rememberGuestPreferences(presented, res, appearance.Locales)
	}
	return res
}

func buildGuestDocumentScreen(
	language, basePath string, appearance authAppearance, opts GuestDocumentOptions,
) guestScreenView {
	t := func(s string) string {
		if s == "" {
			return ""
		}
		return Text(language, s)
	}
	message := t(opts.Message)
	if message == "" && opts.RetryAfterSeconds > 0 {
		message = fmt.Sprintf(Text(language, "Too many attempts. Please try again in %d seconds."), opts.RetryAfterSeconds)
	}
	view := guestScreenView{
		Title:   t(opts.Title),
		Summary: t(opts.Summary),
		Notice:  t(opts.Notice),
		Message: message,
		Info:    t(opts.Info),
		QR:      string(opts.QR),
		Key:     opts.Key,
		Forms:   make([]guestForm, 0, len(opts.Forms)),
		Links:   make([]guestLink, 0, len(opts.Links)),
		Codes:   []string{},
	}
	if len(opts.Codes) > 0 {
		view.Codes = append(view.Codes, opts.Codes...)
	}
	for _, form := range opts.Forms {
		fields := make([]guestField, 0, len(form.Fields))
		for _, field := range form.Fields {
			fields = append(fields, guestField{
				Name:        field.Name,
				Label:       t(field.Label),
				Hint:        t(field.Hint),
				Type:        field.Type,
				Auto:        field.Auto,
				Min:         field.Min,
				Max:         field.Max,
				Placeholder: t(field.Placeholder),
				Value:       field.Value,
				Concealed:   field.Concealed,
			})
		}
		hidden := form.Hidden
		if hidden == nil {
			hidden = map[string]string{}
		}
		view.Forms = append(view.Forms, guestForm{
			Action:    form.Action,
			Fields:    fields,
			Hidden:    hidden,
			Submit:    t(form.Submit),
			Operation: form.Operation,
			Variant:   form.Variant,
		})
	}
	for _, link := range opts.Links {
		view.Links = append(view.Links, guestLink{
			URL:    link.URL,
			Label:  t(link.Label),
			Button: link.Button,
		})
	}
	if opts.Utilities {
		b := guestScreenBuilder{
			base:    basePath,
			lang:    language,
			mode:    appearance.Mode,
			locales: appearance.Locales,
			data:    map[string]any{},
		}
		b.enableUtilities()
		view.Utilities = b.Utilities
	}
	return view
}

type guestDocument struct {
	Screen    string            `json:"screen"`
	Language  string            `json:"language"`
	Mode      string            `json:"mode"`
	Brand     string            `json:"brand"`
	Logo      string            `json:"logo,omitempty"`
	LogoLight string            `json:"logoLight,omitempty"`
	LogoDark  string            `json:"logoDark,omitempty"`
	Labels    map[string]string `json:"labels"`
	View      guestScreenView   `json:"view"`
}

// These Inertia pages start at a document boundary so one-time material is
// never in serialized page props, an X-Inertia response or Inertia history.
func guestAuthPage(
	r *web.Request, screen string, data map[string]any, title string, status int, privateReferrer bool,
) *web.Response {
	request := r.Clone(r.Context())
	request.Header.Del("X-Inertia")
	appearance, _ := r.Context().Value(authAppearanceKey{}).(authAppearance)
	canonicalURL := guestHistoryURL(r.URL, data, screen == guestLogin, appearance.Locales)
	request.RequestURI = canonicalURL
	guest := r.WithHTTP(request)
	language := GuestLanguage(r)
	doc := guestDocument{
		Screen: screen, Language: language, Mode: appearance.Mode, Brand: appearance.Name,
		Logo: appearance.LogoURL, LogoLight: appearance.LogoLightURL, LogoDark: appearance.LogoDarkURL,
		Labels: guestDocumentLabels(language),
	}
	var notice string
	binding := adminauth.DocumentSessionBinding(guest)
	var csrf string
	if guest.HasSession() {
		session := guest.Session()
		csrf = session.Token()
		if guest.Method == http.MethodGet && session.Exists(GuestAuthNoticeKey) {
			notice = GuestAuthNotice
		}
		// Do not share validation/flash state or establish new admin history keys.
		guest.SetSession(nil)
		defer guest.SetSession(session)
	}
	doc.View = makeGuestScreen(guestScreenParams{
		screen:           screen,
		title:            title,
		notice:           notice,
		base:             panelweb.BasePath(r.Context()),
		lang:             language,
		mode:             appearance.Mode,
		locales:          appearance.Locales,
		maxPasswordBytes: adminauth.PasswordHasherFrom(r.Context()).MaxPasswordBytes(),
		data:             data,
	})
	encoded, err := json.Marshal(doc)
	if err != nil {
		return web.Fail(err)
	}
	referrer := "strict-origin"
	if privateReferrer {
		referrer = "no-referrer"
	}
	middleware := inertia.Middleware{RootView: "flint::app"}
	return middleware.Handle(guest, func(r *web.Request) *web.Response {
		inertia.WithoutSSR(r)
		inertia.ViewData(r, "locale", language)
		inertia.ViewData(r, "palette", appearance.Palette)
		inertia.ViewData(r, "mode", appearance.Mode)
		inertia.ViewData(r, "brandName", Text(language, title)+" · "+appearance.Name)
		inertia.ViewData(r, "documentURL", canonicalURL)
		inertia.ViewData(r, "documentCSRF", csrf)
		inertia.ViewData(r, "documentBinding", binding)
		inertia.ViewData(r, "documentStyle", appearance.Style)
		inertia.ViewData(r, "documentReferrer", referrer)
		inertia.ViewData(r, "documentData", template.JS(encoded)) // #nosec G203 -- JSON escapes script terminators.
		return web.Handler(func(*web.Request) *web.Response {
			return inertia.Render(GuestPage).WithStatus(status)
		}).Respond(r)
	})
}

// Inertia writes its page URL to browser history on initialization. Keep the
// public presentation and reset mode, never OAuth codes, fragments or proofs.
func guestHistoryURL(target *url.URL, data map[string]any, loginPage bool, locales locale.Options) string {
	query, safe := target.Query(), url.Values{}
	if language, ok := matchGuestLocale(query.Get("lang"), locales); ok {
		safe.Set("lang", language)
	}
	if theme := query.Get("theme"); validGuestMode(theme) {
		safe.Set("theme", theme)
	}
	for _, key := range []string{"manual", guestFreshParam} {
		if query.Get(key) == "1" {
			safe.Set(key, "1")
		}
	}
	// Preserve only session-validated navigation identifiers. The initial
	// login page can carry its bound attempt into a later GET, including after
	// invalid credentials in a native POST response.
	for _, entry := range []struct{ query, view string }{
		{attemptQuery, attemptQuery},
		{attemptQuery, ssoAttemptField},
		{"linkIntent", "SSOLinkIntent"},
		{providerQuery, ssoProviderField},
	} {
		allowNewAttempt := loginPage && entry.view == attemptQuery
		if value, ok := data[entry.view].(string); ok && value != "" && (allowNewAttempt || value == query.Get(entry.query)) {
			safe.Set(entry.query, value)
		}
	}
	path := target.EscapedPath()
	if len(safe) != 0 {
		return path + "?" + safe.Encode()
	}
	return path
}
