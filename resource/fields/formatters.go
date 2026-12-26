package fields

import "github.com/gratiflow/flint-go/resource"

// ScaledInt declares an integer field displayed and edited with a fixed decimal
// scale (for example decimals=2 stores 1250 for 12.50) while keeping exact
// int64 values on the wire.
func ScaledInt(key, label string, decimals int, options ...Option) resource.Field {
	f := Integer(key, label, options...)
	if decimals > 0 {
		f.ScaleDecimals = decimals
	}
	return f
}

// Bytes formats a readable integer byte count as a human-readable size (B/KB/MB/GB/TB).
func Bytes() Option {
	return func(f *resource.Field) { f.Format = resource.Bytes }
}

// DurationMs formats a readable integer millisecond value as a human-readable duration.
func DurationMs() Option {
	return func(f *resource.Field) { f.Format = resource.DurationMs }
}
