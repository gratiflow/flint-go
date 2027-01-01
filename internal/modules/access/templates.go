package access

import (
	"fmt"
	"slices"

	"github.com/gratiflow/flint-go/internal/rbac"
)

// PermissionTemplate names a selection in the role editor. It grants no access
// and is never used to seed roles. IDs follow the role ID format.
type PermissionTemplate struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Keys  []string `json:"keys"`
}

func builtinTemplates(roles []Role) []PermissionTemplate {
	keys := make(map[string][]string, len(roles))
	for _, role := range roles {
		keys[role.ID] = role.Permissions
	}
	return []PermissionTemplate{
		{ID: "readonly", Label: "Read-only", Keys: keys["viewer"]},
		{ID: "editor", Label: "Resource editor", Keys: keys["editor"]},
		{ID: "team-admin", Label: "Team administrator", Keys: keys["administrator"]},
	}
}

func validatePermissionTemplates(templates []PermissionTemplate, registered map[string]bool) error {
	seen := make(map[string]bool)
	for _, t := range builtinTemplates(nil) {
		seen[t.ID] = true
	}
	for _, t := range templates {
		if seen[t.ID] {
			return fmt.Errorf("flint: duplicate permission template ID %q", t.ID)
		}
		seen[t.ID] = true
		// Share the role editor's ID, label and unique permission constraints.
		change := rbac.Change{Operation: CreateRole, Role: Role{ID: t.ID, Name: t.Label, Permissions: t.Keys}}
		if len(t.Keys) == 0 || change.Validate() != nil {
			return fmt.Errorf("flint: invalid permission template %q", t.ID)
		}
		for _, key := range t.Keys {
			if !registered[key] {
				return fmt.Errorf("flint: permission template %q references unregistered permission %q", t.ID, key)
			}
		}
	}
	return nil
}

// PermissionTemplates narrows the built-ins to the current grant set. Custom
// templates represent exact workflows and disappear if any key is unavailable.
func (p *Service) PermissionTemplates(assignable []string) []PermissionTemplate {
	allowed := make(map[string]bool, len(assignable))
	for _, key := range assignable {
		allowed[key] = true
	}
	missing := func(key string) bool { return !allowed[key] }
	var out []PermissionTemplate
	for _, t := range builtinTemplates(p.State.StarterRoles) {
		t.Keys = slices.DeleteFunc(slices.Clone(t.Keys), missing)
		if len(t.Keys) != 0 {
			out = append(out, t)
		}
	}
	for _, t := range p.Config.PermissionTemplates {
		if !slices.ContainsFunc(t.Keys, missing) {
			t.Keys = slices.Clone(t.Keys)
			out = append(out, t)
		}
	}
	return out
}
