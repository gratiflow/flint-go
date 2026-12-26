package fields

import "github.com/gratiflow/flint-go/resource"

// Password declares a write-only secret text field with keep-on-blank update semantics.
// Password fields are never readable, never exported or logged in history, and
// submitting an empty value on Update preserves the existing stored secret.
func Password(key, label string, options ...Option) resource.Field {
	f := resource.Field{
		Key:    key,
		Label:  label,
		Kind:   resource.Password,
		Read:   false,
		Create: true,
		Update: true,
	}
	for _, option := range options {
		if option != nil {
			option(&f)
		}
	}
	return f
}
