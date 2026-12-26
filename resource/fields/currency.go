package fields

import "github.com/gratiflow/flint-go/resource"

// Currency formats an integer amount in minor units for display.
// Editing still accepts the exact integer, without floating-point conversion.
func Currency(code string) Option {
	return func(f *resource.Field) { f.Currency = code }
}

// CurrencyColumn resolves a record's ISO-4217 currency code dynamically from
// another readable field key on the same row.
func CurrencyColumn(fieldKey string) Option {
	return func(f *resource.Field) { f.CurrencyColumn = fieldKey }
}

// MoneyMinor declares an integer minor-unit currency field whose wire contract
// remains strictly int64 while browser clients render an exact decimal input
// (converting without floating-point arithmetic using the ISO-4217 exponent).
func MoneyMinor(key, label string, options ...Option) resource.Field {
	f := Integer(key, label, options...)
	f.MoneyInput = true
	return f
}
