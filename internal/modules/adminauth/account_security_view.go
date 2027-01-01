package adminauth

import (
	"slices"
	"strconv"
	"strings"

	"github.com/gratiflow/flint-go/internal/adminauth"
)

const (
	factorDisableAction      = "disable_factor"
	accountPasswordField     = "password"
	securityOTPAutocomplete  = "one-time-code"
	securityNewPassword      = "new-password"
	securityConfirmField     = "password_confirmation"
	securityCodeField        = "code"
	accountEmailField        = "email"
	lengthRequirementHint    = "Use at least 12 characters and at most 72 bytes."
	lengthRequirementHintFmt = "Use at least 12 characters and at most %d bytes."
)

func (t Translator) passwordLengthHint(maxBytes int) string {
	if maxBytes <= 0 || maxBytes == 72 {
		return t(lengthRequirementHint)
	}
	return strings.Replace(t(lengthRequirementHintFmt), "%d", strconv.Itoa(maxBytes), 1)
}

func (t Translator) securityMessage(key string, maxBytes int) string {
	if key == lengthRequirementHintFmt {
		return t.passwordLengthHint(maxBytes)
	}
	return t(key)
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
	Links   []guestLink      `json:"links,omitempty"`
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
	RemainingCodes                                          int
	RecoveryLogin                                           bool
	RecoveryURL, ResumeFactorURL                            string
	Section, Action, Email, PendingEmail, Message, LoginURL string
	Factor                                                  accountFactorView
	Mail                                                    bool
	Providers                                               Providers
	Linked                                                  []string
	SSOOnly, SSOFresh                                       bool
	SSOReauthURL                                            string
	MaxPasswordBytes                                        int
}

func securityAccountView(state accountSecurityState, t Translator) accountSecurityView {
	if state.SSOOnly {
		return ssoOnlySecurityAccountView(state, t)
	}
	factor := state.Factor
	v := accountSecurityView{
		Action: state.Action, Message: t.securityMessage(state.Message, state.MaxPasswordBytes), Sections: []securitySection{},
	}
	current := securityInput{
		Name: CurrentPasswordField, Label: t("Current password"), Type: accountPasswordField, Autocomplete: "current-password",
	}
	reauth := []securityInput{current}
	if factor.CodeLabel != "" {
		reauth = append(reauth, securityInput{
			Name: securityCodeField, Label: t(factor.CodeLabel),
			Autocomplete: securityOTPAutocomplete, Max: adminauth.RecoveryCodeLength,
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
		appendSSOProviderSections(&v, state, t, reauth, !factor.Locked)
	}
	if state.Section != AccountSectionName && !factor.Locked {
		hints := []string{t("Sign in again after changing your password.")}
		add("security-password-heading", "Change password", hints, extendSecurityInputs(reauth,
			securityInput{
				Name: accountPasswordField, Label: t("New password"), Hint: t.passwordLengthHint(state.MaxPasswordBytes),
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
		v.Sections = append(v.Sections, factorSections(state, t, reauth)...)
	}
	return v
}

func factorSections(state accountSecurityState, t Translator, reauth []securityInput) []securitySection {
	factor := state.Factor
	section := securitySection{
		ID: "security-factor-heading", Title: t("Two-step verification"),
		Text: []string{t(factor.Status)}, Inputs: reauth, Buttons: factor.buttons(t),
	}
	if state.ResumeFactorURL != "" {
		section.Links = []guestLink{{URL: state.ResumeFactorURL, Label: t("Continue setup")}}
	}
	if !factor.Replace {
		return []securitySection{section}
	}
	section.Text = append(section.Text, t.RecoveryCodeStatus(state.RemainingCodes)...)
	section.Text = append(section.Text, t("Regenerating codes replaces all saved codes and signs you out."))
	if state.RecoveryURL != "" && state.ResumeFactorURL == "" {
		section.Links = []guestLink{{URL: state.RecoveryURL, Label: t("Recover administrator access")}}
	}
	if !state.RecoveryLogin {
		return []securitySection{section}
	}
	section.Text = append(section.Text, t("Your recovery code was verified at sign-in. Confirm your password to continue."))
	section.Inputs = reauth[:1]
	if !factor.CanDisable {
		return []securitySection{section}
	}
	factor.CanDisable = false
	section.Buttons = factor.buttons(t)
	label := t("Disable two-step verification")
	return []securitySection{section, {
		ID: "security-disable-heading", Title: label, Inputs: reauth,
		Buttons: []securityButton{{Action: factorDisableAction, Label: label, Secondary: true}},
	}}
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
	if factor.Replace {
		controls = append(controls, securityButton{Action: "regenerate_codes", Label: t("Regenerate recovery codes"), Secondary: true})
	}
	if factor.CanDisable {
		controls = append(controls, securityButton{
			Action: factorDisableAction, Label: t("Disable two-step verification"), Secondary: true,
		})
	}
	return controls
}

func ssoOnlySecurityAccountView(state accountSecurityState, t Translator) accountSecurityView {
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
	appendSSOProviderSections(&v, state, t, nil, state.SSOFresh)
	return v
}

func appendSSOProviderSections(
	v *accountSecurityView, state accountSecurityState, t Translator, inputs []securityInput, allowActions bool,
) {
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
				Action: action, Label: t.provider(label, p.Label), Secondary: linked,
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
