package adminauth

import (
	"context"
	_ "embed"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

//go:embed auth.ru.json
var authRussianJSON []byte

var authRussian = func() map[string]string {
	var messages map[string]string
	if err := json.Unmarshal(authRussianJSON, &messages); err != nil {
		panic("flint: invalid embedded Russian authentication catalog: " + err.Error())
	}
	return messages
}()

// Text translates embedded account forms using the resolved UI language.
func Text(lang, text string) string {
	if locale.Base(lang) == "ru" {
		if translated, ok := authRussian[text]; ok {
			return translated
		}
	}
	return text
}

// Translator resolves authentication UI keys for one request.
type Translator func(string) string

// NewTranslator keeps the built-in authentication catalog as the last fallback.
func NewTranslator(ctx context.Context, language string) Translator {
	return func(key string) string {
		if key == "" {
			return ""
		}
		if value, ok := panelweb.TranslateMessage(ctx, language, key); ok && validAuthTemplate(key, value) {
			return value
		}
		return Text(language, key)
	}
}

// SecurityMessages keeps the current form notice separate from the settings
// reloaded on a language change. Never include submitted form values.
func SecurityMessages(ctx context.Context, render func(Translator) string) map[string]string {
	messages := make(map[string]string)
	for _, spec := range panelweb.LocaleOptions(ctx).Supported {
		messages[spec.Code] = render(NewTranslator(ctx, spec.Code))
	}
	return messages
}

// Authentication templates take exactly one argument. Only the original
// placeholder is allowed, and no catalog text is interpreted as a format string.
func validAuthTemplate(key, value string) bool {
	for _, token := range []string{"{provider}", "%d", "%s"} {
		if strings.Contains(key, token) {
			before, after, found := strings.Cut(value, token)
			return found && !strings.ContainsAny(before, "{}%") && !strings.ContainsAny(after, "{}%")
		}
	}
	return true
}

func (t Translator) provider(key, label string) string {
	return strings.Replace(t(key), "{provider}", label, 1)
}

// RecoveryCodeStatus exposes only the remaining count on account settings.
func (t Translator) RecoveryCodeStatus(remaining int) []string {
	lines := []string{strings.Replace(t("Unused recovery codes remaining: %d."), "%d", strconv.Itoa(remaining), 1)}
	switch {
	case remaining == 0:
		lines = append(lines, t("No unused recovery codes remain. Regenerate codes to create a new set."))
	case remaining <= 2:
		lines = append(lines, t("You are running low on recovery codes. Regenerate them now."))
	}
	return lines
}

// TwoFactorMessage leaves arbitrary host feedback and session notices alone.
func (t Translator) TwoFactorMessage(message string, retryAfter int) string {
	if message == "" && retryAfter > 0 {
		const key = "Too many attempts. Please try again in %d seconds."
		return strings.Replace(t(key), "%d", strconv.Itoa(retryAfter), 1)
	}
	switch message {
	case "The provided two-factor authentication code was invalid.",
		"Check the verification code and try again.",
		"The provided password is incorrect.",
		"Your login has expired. Please log in again.",
		"Your two-factor settings changed. Please try again.",
		"Check your details and try again.",
		"The security service is temporarily unavailable.",
		"Too many attempts. Please try again shortly.":
		return t(message)
	}
	return message
}
