package fields

import "github.com/gratiflow/flint-go/resource"

// Badges displays a text or boolean field using the label and tone for its stored value.
// Boolean keys must be "true" or "false".
// Tones are neutral, info, warning, success and danger.
func Badges(values map[string]resource.Badge) Option {
	return func(f *resource.Field) { f.Badges = resource.CloneBadges(values) }
}
