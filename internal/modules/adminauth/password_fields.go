package adminauth

import (
	"encoding/json/v2"
	"errors"
	"mime"

	"go.laravel.com/validation"
	"go.laravel.com/web"
)

// CurrentPasswordField is excluded from trimming and old input by Laravel.
const CurrentPasswordField = "current_password"

func bindSecurityForm(r *web.Request) (securityForm, error) {
	form, err := r.Bind[securityForm]()
	if err == nil {
		form.Current, form.Confirm, err = ReadSecurityPasswords(r)
	}
	return form, err
}

// ReadSecurityPasswords accepts the old field names from previously rendered
// forms. A request supplying two names for the same credential is invalid,
// even when one is blank.
func ReadSecurityPasswords(r *web.Request) (current, confirm string, err error) {
	input, err := r.Bind[struct {
		Current    validation.Sometimes[string]  `json:"current_password"`      //nolint:tagliatelle // Laravel password field.
		Confirm    validation.Sometimes[string]  `json:"password_confirmation"` //nolint:tagliatelle // Laravel password field.
		OldCurrent validation.Sometimes[*string] `json:"current"`
		OldConfirm validation.Sometimes[*string] `json:"confirm"`
	}]()
	if err != nil {
		return "", "", err
	}
	if input.Current.Present && input.OldCurrent.Present || input.Confirm.Present && input.OldConfirm.Present {
		return "", "", errors.New("ambiguous password fields")
	}
	if !input.OldCurrent.Present && !input.OldConfirm.Present {
		return input.Current.Value, input.Confirm.Value, nil
	}

	// TrimStrings has already transformed legacy values. Laravel keeps the
	// bounded body of ordinary forms and JSON available after binding.
	legacy := struct {
		Current *string `json:"current"`
		Confirm *string `json:"confirm"`
	}{input.OldCurrent.Value, input.OldConfirm.Value}
	if r.IsJSON() {
		err = json.UnmarshalRead(r.Body, &legacy)
	} else if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media == "application/x-www-form-urlencoded" {
		err = r.ParseForm()
		// Laravel binds the last value of a repeated scalar, including an empty one.
		if values := r.PostForm["current"]; len(values) > 0 {
			legacy.Current = &values[len(values)-1]
		}
		if values := r.PostForm["confirm"]; len(values) > 0 {
			legacy.Confirm = &values[len(values)-1]
		}
	}
	if legacy.Current != nil {
		input.Current.Value = *legacy.Current
	}
	if legacy.Confirm != nil {
		input.Confirm.Value = *legacy.Confirm
	}
	return input.Current.Value, input.Confirm.Value, err
}
