package fields

import "github.com/gratiflow/flint-go/resource"

// Currency formats an integer amount in minor units for display.
// Editing still accepts the exact integer, without floating-point conversion.
func Currency(code string) Option {
	return func(f *resource.Field) { f.Currency = code }
}
