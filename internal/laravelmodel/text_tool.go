package laravelmodel

import (
	"fmt"

	"github.com/gratiflow/flint-go/resource"
)

// Only top-level resource inputs and single-record form actions host text tools.
// Check the editor settings as well as the kind. A file field, for example,
// has kind text and stores an object key.
func validateTextTools(fields []resource.Field, allowed bool) error {
	for _, f := range fields {
		if f.TextTool != "" {
			switch {
			case !allowed:
				return fmt.Errorf("field %q: TextTool requires a resource form or single-record form action", f.Key)
			case !resourceKey.MatchString(f.TextTool):
				return fmt.Errorf("field %q: invalid TextTool ID %q", f.Key, f.TextTool)
			case f.Kind != resource.Text && f.Kind != resource.Textarea, f.Component != "", f.Slug != nil,
				f.Upload != nil, f.UploadProfile != nil, f.ConfigureUpload != nil, f.ActionFile != nil,
				f.Gallery != nil, f.Rating != nil, f.Tree != nil, f.ChoiceMode != "", f.ChoiceSearchColumn != "",
				len(f.Options) != 0, f.QuickCreate != nil, f.RelationMany, len(f.MorphTargets) != 0, len(f.PivotFields) != 0:
				return fmt.Errorf("field %q: TextTool requires a built-in Text or Textarea input", f.Key)
			}
		}
		if f.JSONRepeater != nil {
			if err := validateTextTools(f.JSONRepeater.Fields, false); err != nil {
				return err
			}
		}
		if f.JSONObject != nil {
			if err := validateTextTools(f.JSONObject.Fields, false); err != nil {
				return err
			}
		}
		if err := validateTextTools(f.PivotFields, false); err != nil {
			return err
		}
	}
	return nil
}
