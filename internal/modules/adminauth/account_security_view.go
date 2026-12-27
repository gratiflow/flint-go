package adminauth

import (
	"fmt"
	"slices"

	"github.com/gratiflow/flint-go/internal/adminauth"
)

const (
	accountPasswordField     = "password"
	securityOTPAutocomplete  = "one-time-code"
	securityNewPassword      = "new-password"
	securityConfirmField     = "confirm"
	securityCodeField        = "code"
	accountEmailField        = "email"
	lengthRequirementHint    = "Use at least 12 characters and at most 72 bytes."
	lengthRequirementHintFmt = "Use at least 12 characters and at most %d bytes."
)

func passwordLengthHint(locale string, maxBytes int) string {
	if maxBytes <= 0 || maxBytes == 72 {
		return Text(locale, lengthRequirementHint)
	}
	return fmt.Sprintf(Text(locale, lengthRequirementHintFmt), maxBytes)
}

type securityInput struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	Hint         string `json:"hint,omitempty"`
	Type         string `json:"type,omitempty"`
	Autocomplete string `json:"autocomplete,omitempty"`
	InputMode    string `json:"inputMode,omitempty"`
	Min          int    `json:"min,omitzero"`
	Max          int    `json:"max,omitzero"`
}

type securityButton struct {
	Action    string `json:"action"`
	Label     string `json:"label"`
	Secondary bool   `json:"secondary,omitempty"`
}

type securitySection struct {
	ID      string           `json:"id"`
	Title   string           `json:"title"`
	Text    []string         `json:"text,omitempty"`
	Inputs  []securityInput  `json:"inputs,omitempty"`
	Buttons []securityButton `json:"buttons,omitempty"`
}

type accountSecurityView struct {
	Action        string            `json:"action"`
	Message       string            `json:"message,omitempty"`
	LockedMessage string            `json:"lockedMessage,omitempty"`
	LoginURL      string            `json:"loginUrl,omitempty"`
	LoginLabel    string            `json:"loginLabel,omitempty"`
	Sections      []securitySection `json:"sections"`
}

type accountSecurityState struct {
	Section, Action, Email, PendingEmail, Message, LoginURL string
	Factor                                                  accountFactorView
	Mail                                                    bool
	Providers                                               Providers
	Linked                                                  []string
	SSOOnly, SSOFresh                                       bool
	SSOReauthURL                                            string
	MaxPasswordBytes                                        int
}

func securityAccountView(state accountSecurityState, locale string) accountSecurityView {
	t := func(text string) string { return Text(locale, text) }
	if state.SSOOnly {
		return ssoOnlySecurityAccountView(state, locale)
	}
	factor := state.Factor
	v := accountSecurityView{Action: state.Action, Message: t(state.Message), Sections: []securitySection{}}
	current := securityInput{
		Name: "current", Label: t("Current password"), Type: accountPasswordField, Autocomplete: "current-password",
	}
	reauth := []securityInput{current}
	if factor.CodeLabel != "" {
		reauth = append(reauth, securityInput{
			Name: securityCodeField, Label: t(factor.CodeLabel), Autocomplete: securityOTPAutocomplete, Max: 32,
		})
	}
	add := func(id, title string, paragraphs []string, inputs []securityInput, buttons ...securityButton) {
		v.Sections = append(v.Sections, securitySection{ID: id, Title: t(title), Text: paragraphs, Inputs: inputs, Buttons: buttons})
	}
	button := func(action, label string, secondary bool) securityButton {
		return securityButton{Action: action, Label: t(label), Secondary: secondary}
	}
	if factor.Locked {
		v.LockedMessage, v.LoginURL, v.LoginLabel = t(factor.Status), state.LoginURL, t("Sign in with password")
	}
	if state.Section != securitySectionName {
		text := []string{state.Email}
		if !state.Mail {
			text = append(text, t("Email delivery must be configured to change your sign-in email."))
		}
		add("security-email-heading", "Sign-in email", text, nil)
	}
	if factor.SendCode {
		add("security-verification-heading", "Verify with your current email", nil, []securityInput{current},
			button("send_reauth", "Send a verification code to the current address", true))
	}
	if state.Section != securitySectionName {
		appendSSOProviderSections(&v, state, locale, reauth, !factor.Locked)
	}
	if state.Section != AccountSectionName && !factor.Locked {
		hints := []string{t("Sign in again after changing your password.")}
		add("security-password-heading", "Change password", hints, extendSecurityInputs(reauth,
			securityInput{
				Name: accountPasswordField, Label: t("New password"), Hint: passwordLengthHint(locale, state.MaxPasswordBytes),
				Type: accountPasswordField, Autocomplete: securityNewPassword, Min: 12,
			},
			securityInput{
				Name: securityConfirmField, Label: t("Confirm password"),
				Type: accountPasswordField, Autocomplete: securityNewPassword, Min: 12,
			}),
			button(accountPasswordField, "Change password", false))
	}
	if state.Mail && state.Section != securitySectionName {
		if state.PendingEmail != "" {
			add("confirm-email", "Confirm your new email", []string{t("Enter the code sent to") + " " + state.PendingEmail + "."},
				[]securityInput{{
					Name: securityCodeField, Label: t("Code from the new email address"),
					Autocomplete: securityOTPAutocomplete, InputMode: "numeric", Max: 8,
				}},
				button("confirm_email", "Confirm email", false))
		}
		if !factor.Locked {
			add("security-change-email-heading", "Change email", nil, extendSecurityInputs(reauth,
				securityInput{
					Name: accountEmailField, Label: t("New email"), Type: accountEmailField, Autocomplete: accountEmailField, Max: 254,
				}),
				button(accountEmailField, "Send code to the new address", false))
		}
	}
	if state.Section != AccountSectionName && !factor.Locked {
		add("security-factor-heading", "Two-step verification", []string{t(factor.Status)}, reauth, factor.buttons(t)...)
	}
	return v
}

func (factor accountFactorView) buttons(t func(string) string) []securityButton {
	if !factor.CanConfigure {
		return nil
	}
	label := "Set up two-step verification"
	if factor.Replace {
		label = "Replace verification method"
	}
	controls := []securityButton{{Action: "setup_factor", Label: t(label)}}
	if factor.CanDisable {
		controls = append(controls, securityButton{
			Action: "disable_factor", Label: t("Disable two-step verification"), Secondary: true,
		})
	}
	return controls
}

func ssoOnlySecurityAccountView(state accountSecurityState, locale string) accountSecurityView {
	t := func(text string) string { return Text(locale, text) }
	v := accountSecurityView{Action: state.Action, Message: t(state.Message), Sections: []securitySection{}}
	if !state.SSOFresh && state.SSOReauthURL != "" {
		v.LockedMessage = t("Confirm your identity with SSO before changing linked providers.")
		v.LoginURL = state.SSOReauthURL
		v.LoginLabel = t("Re-authenticate with SSO")
	}
	if state.Section == securitySectionName {
		return v
	}
	v.Sections = append(v.Sections, securitySection{
		ID: "security-email-heading", Title: t("Sign-in email"), Text: []string{state.Email},
	})
	appendSSOProviderSections(&v, state, locale, nil, state.SSOFresh)
	return v
}

func appendSSOProviderSections(
	v *accountSecurityView, state accountSecurityState, locale string, inputs []securityInput, allowActions bool,
) {
	t := func(text string) string { return Text(locale, text) }
	for _, p := range state.Providers {
		status, action, label := "Link your account to sign in with SSO.", linkSSOAction, "Link {provider}"
		linked := slices.Contains(state.Linked, p.Key)
		if linked {
			status, action, label = "Your SSO account is linked.", unlinkSSOAction, "Unlink {provider}"
		}
		if p.Key != adminauth.DefaultSSOProvider {
			action += ":" + p.Key
		}
		var controls []securityButton
		canAct := allowActions && (!state.SSOOnly || !linked || len(state.Linked) > 1)
		if canAct {
			controls = append(controls, securityButton{
				Action: action, Label: providerText(locale, label, p.Label), Secondary: linked,
			})
		}
		v.Sections = append(v.Sections, securitySection{
			ID: "security-sso-" + p.Key + "-heading", Title: p.Label, Text: []string{t(status)},
			Inputs: inputs, Buttons: controls,
		})
	}
}

func extendSecurityInputs(base []securityInput, inputs ...securityInput) []securityInput {
	return append(base[:len(base):len(base)], inputs...)
}
