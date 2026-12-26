package fields

import (
	"slices"

	"github.com/gratiflow/flint-go/resource"
)

// JSONObject declares an inline structured object editor backed by db.JSON[Obj].
func JSONObject[Obj any](key, label string, subfields []resource.Field, options ...Option) resource.Field {
	f := field(key, label, resource.JSONObject, options)
	if f.JSONObject == nil {
		f.JSONObject = &resource.JSONObjectConfig{}
	}
	f.JSONObject.Fields = slices.Clone(subfields)
	for _, sf := range subfields {
		if len(sf.Options) > 0 {
			if f.JSONObject.Choices == nil {
				f.JSONObject.Choices = make(map[string][]resource.Choice)
			}
			f.JSONObject.Choices[sf.Key] = slices.Clone(sf.Options)
		}
	}
	return f
}
