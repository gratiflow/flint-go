package commands

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gratiflow/flint-go/internal/locale"
)

const (
	development       = "development"
	unavailableAssets = "unavailable"
)

type expectation struct{ flag, value string }

func (c *doctorCommand) expect(name string) func(string) error {
	return func(value string) error {
		c.expectations = append(c.expectations, expectation{name, value})
		return nil
	}
}

func (s DoctorSnapshot) upgradeChecks(expected []expectation) []DoctorCheck {
	var fetch []string
	if s.fetchRoutes != nil {
		fetch = s.fetchRoutes()
	}
	checks := []DoctorCheck{{
		ID: "registry.routes", Status: statusOK,
		Message: fmt.Sprintf("%d named panel routes, %d named fetch targets. Check authorization with application requests.",
			len(s.routes), len(fetch)),
	}}
	if s.fetchRoutes != nil && fetch == nil {
		checks[0].Status = statusWarn
		checks[0].Message = fmt.Sprintf("%d named panel routes. Fetch declarations unavailable before route registration.",
			len(s.routes))
	}
	if s.translations.ID != "" {
		checks = append(checks, s.translations)
	}
	if len(expected) == 0 {
		return checks
	}
	check := DoctorCheck{ID: "client.expectations", Status: statusOK, Message: "All requested upgrade checks passed"}
	for i, e := range expected {
		if !s.matches(e, fetch) {
			check.Status = statusFail
			check.Message = "Missing or mismatched upgrade requirements"
			// Arguments can contain arbitrary input. Identify the check without echoing its value.
			check.Details = append(check.Details, fmt.Sprintf("Requirement %d (--%s) failed", i+1, e.flag))
		}
	}
	return append(checks, check)
}

func (s DoctorSnapshot) matches(e expectation, fetch []string) bool {
	if e.value == "" {
		return false
	}
	switch e.flag {
	case "expect-go":
		return s.GoModuleVersion == e.value
	case "expect-sdk":
		return s.SDKVersion == e.value
	case "expect-fingerprint":
		return strings.EqualFold(s.SDKFingerprint, e.value)
	case "require-capability":
		return slices.Contains(s.Capabilities, e.value)
	case "require-route":
		return slices.Contains(s.routes, e.value)
	case "require-fetch":
		return slices.Contains(fetch, e.value)
	}
	return false
}

// Only the host's shared dictionaries are observable here. Client catalogs
// and strings provided by application services are checked independently.
func checkTranslations(options locale.Options) DoctorCheck {
	check := DoctorCheck{ID: "client.translations", Status: statusOK, Message: "No shared host dictionary configured"}
	if len(options.Messages) == 0 {
		return check
	}
	keys := make(map[string]bool)
	for _, lang := range options.Supported {
		tag := strings.ToLower(lang.Code)
		base, _, _ := strings.Cut(tag, "-")
		for _, code := range []string{base, tag} {
			for key := range options.Messages[code] {
				keys[key] = true
			}
		}
	}
	check.Message = fmt.Sprintf("%d shared host keys across %d locales", len(keys), len(options.Supported))
	for _, lang := range options.Supported {
		dict := options.MessagesFor(lang.Code)
		missing := 0
		for key := range keys {
			if strings.TrimSpace(dict[key]) == "" {
				missing++
			}
		}
		if missing > 0 {
			check.Status = statusWarn
			check.Details = append(check.Details, fmt.Sprintf("%s missing %d translation(s)", lang.Code, missing))
		}
	}
	return check
}
