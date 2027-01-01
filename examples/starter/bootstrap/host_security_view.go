package bootstrap

import (
	"context"

	"github.com/gratiflow/flint-go"
)

// These sections use the built-in Security page in both clients. Only
// presentation data crosses the Inertia boundary.
type hostSecurityView struct {
	Action            string                `json:"action"`
	ActiveSettingsURL string                `json:"activeSettingsUrl"`
	Title             string                `json:"title"`
	Message           string                `json:"message,omitempty"`
	Sections          []hostSecuritySection `json:"sections"`
}

type hostSecuritySection struct {
	ID      string               `json:"id"`
	Title   string               `json:"title"`
	Text    []string             `json:"text,omitempty"`
	Inputs  []hostPasswordInput  `json:"inputs,omitempty"`
	Buttons []hostSecurityButton `json:"buttons,omitempty"`
	Links   []hostSecurityLink   `json:"links,omitempty"`
}

type hostSecurityLink struct {
	URL   string `json:"url"`
	Label string `json:"label"`
}

type hostPasswordInput struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	Type         string `json:"type"`
	Autocomplete string `json:"autocomplete"`
}

type hostSecurityButton struct {
	Action    string `json:"action"`
	Label     string `json:"label"`
	Secondary bool   `json:"secondary,omitempty"`
}

func (s *hostSecurity) view(ctx context.Context, owner, url, result, language string) hostSecurityView {
	t := func(english, russian string) string {
		if language == "ru" {
			return russian
		}
		return english
	}
	view := hostSecurityView{
		Action: url, ActiveSettingsURL: url, Title: t("Password and sessions", "Пароль и сеансы"),
	}
	input := func(name, label, autocomplete string) hostPasswordInput {
		return hostPasswordInput{Name: name, Label: label, Type: "password", Autocomplete: autocomplete}
	}
	current := input("current_password", t("Current password", "Текущий пароль"), "current-password")
	sessions := hostSecuritySection{
		ID: "other-devices", Title: t("Other devices", "Другие устройства"),
		Text:    []string{t("You’ll stay signed in on this device.", "На этом устройстве вы останетесь в системе.")},
		Inputs:  []hostPasswordInput{current},
		Buttons: []hostSecurityButton{{Action: logoutOtherDevices, Label: t("Sign out other devices", "Выйти на других устройствах")}},
	}
	password := hostSecuritySection{
		ID: passwordSection, Title: t("Change password", "Смена пароля"),
		Text: []string{t("Choose a different password with at least 8 characters. Other devices will be signed out.",
			"Выберите другой пароль длиной от 8 символов. Сеансы на других устройствах завершатся.")},
		Inputs: []hostPasswordInput{
			current,
			input("password", t("New password", "Новый пароль"), "new-password"),
			input("password_confirmation", t("Confirm new password", "Повторите новый пароль"), "new-password"),
		},
		Buttons: []hostSecurityButton{{Action: changePassword, Label: t("Change password", "Сменить пароль")}},
	}
	if s.tokens {
		sessions.Text = append(sessions.Text, t("Signing out won’t revoke your API tokens.", "При выходе API-токены сохранятся."))
		password.Text = append(password.Text, t("Existing API tokens stay valid unless you choose to revoke them.",
			"API-токены останутся действительными, если вы их не отзовёте."))
		password.Buttons = append(password.Buttons, hostSecurityButton{
			Action: changeAndRevoke, Secondary: true,
			Label: t("Change password and revoke all my API tokens", "Сменить пароль и отозвать все мои API-токены"),
		})
		password.Links = []hostSecurityLink{{
			URL:   flint.PanelURLFromContext(ctx, "/settings/api-tokens"),
			Label: t("Manage my API tokens", "Управление моими API-токенами"),
		}}
	}
	if result == revokeFailed {
		password.Text, password.Buttons, password.Inputs = nil, nil, nil
	}
	if messages := s.messages(result); messages != nil {
		view.Message = t(messages["en"], messages["ru"])
	}
	view.Sections = []hostSecuritySection{sessions, password}
	if s.activeDevices != nil {
		labels, err := s.activeDevices(ctx, owner)
		if err != nil {
			view.Sections[0].Text = append(view.Sections[0].Text,
				t("Could not load active devices.", "Не удалось загрузить список устройств."))
		} else if len(labels) != 0 {
			view.Sections = append(view.Sections, hostSecuritySection{
				ID: "active-devices", Title: t("Active devices", "Активные устройства"), Text: labels,
			})
		}
	}
	return view
}

func (s *hostSecurity) messages(result string) map[string]string {
	var en, ru string
	switch result {
	case "invalid":
		en = "Check the fields and make sure the new passwords match."
		ru = "Проверьте поля и убедитесь, что новые пароли совпадают."
	case "incorrect":
		en, ru = "The current password is incorrect.", "Текущий пароль указан неверно."
	case logoutOtherDevices:
		en, ru = "Signed out on other devices.", "Сеансы на других устройствах завершены."
	case changePassword:
		en, ru = "Password changed.", "Пароль изменён."
	case changeAndRevoke:
		en = "Password changed. All your API tokens were revoked."
		ru = "Пароль изменён. Все ваши API-токены отозваны."
	case revokeFailed:
		en = "Password changed. Could not revoke your API tokens. Retry revocation in API tokens."
		ru = "Пароль изменён. Не удалось отозвать API-токены. Повторите отзыв в разделе «API-токены»."
	default:
		return nil
	}
	if s.tokens && (result == changePassword || result == logoutOtherDevices) {
		en += " Your API tokens are still valid."
		ru += " Ваши API-токены по-прежнему действуют."
	}
	return map[string]string{"en": en, "ru": ru}
}
