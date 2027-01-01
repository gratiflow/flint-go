package access

import (
	"errors"
	"fmt"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

type CompileInput struct {
	Independent, Installed, Appearance  bool
	Resources                           map[string]laravelmodel.Compiled
	Pages                               map[string]string
	Routes, Widgets, Slots, Permissions []string
}

func ValidateWithoutAccess(in CompileInput) error {
	if in.Installed {
		return errors.New("flint: Access module requires AccessConfig")
	}
	if len(in.Routes) > 0 {
		return fmt.Errorf("flint: permission %q requires AccessConfig", in.Routes[0])
	}
	if len(in.Widgets) > 0 {
		return fmt.Errorf("flint: widget permission %q requires AccessConfig", in.Widgets[0])
	}
	if len(in.Slots) > 0 {
		return fmt.Errorf("flint: slot permission %q requires AccessConfig", in.Slots[0])
	}
	for _, compiled := range in.Resources {
		if actions, ok := compiled.(laravelmodel.ActionExecutable); ok {
			if keys := actions.ActionPermissions(); len(keys) != 0 {
				return fmt.Errorf("flint: action permission %q requires AccessConfig", keys[0])
			}
		}
	}
	return nil
}

func (ops *State) Compile(cfg *Config, in CompileInput) error {
	if !in.Independent && (in.Pages[AdministratorsPage] == ID ||
		in.Pages[AdministratorGridPage] == ID) {
		return errors.New("flint: the administrators directory requires independent authentication")
	}
	if cfg == nil {
		return ValidateWithoutAccess(in)
	}
	if cfg.RefreshInterval < 0 || cfg.MaxAge < 0 || (cfg.Bus != nil && cfg.RedisConnection != "") {
		return errors.New("flint: invalid access refresh or bus configuration")
	}
	keys, operations := collectAccessPermissions(in, cfg)
	for key := range keys {
		if !rbac.ValidPermission(key) {
			return fmt.Errorf("flint: invalid permission %q", key)
		}
	}
	if err := cfg.validatePolicies(keys); err != nil {
		return err
	}
	if err := validatePermissionTemplates(cfg.PermissionTemplates, keys); err != nil {
		return err
	}
	ops.permissions = keys
	ops.ownerPermissions = cfg.superuserPermissions(keys)
	ops.StarterRoles = rbac.StarterRoles(keys, operations)
	return nil
}

func collectAccessPermissions(in CompileInput, cfg *Config) (map[string]bool, map[string]resource.Operation) {
	keys := map[string]bool{Manage: true}
	operations := make(map[string]resource.Operation)
	if cfg.Source == nil {
		for _, perm := range rbac.AllGranularAccessPermissions {
			keys[perm] = true
		}
	}
	if in.Appearance {
		keys[AppearanceUpdate] = true
	}
	for key, compiled := range in.Resources {
		registerResourcePermissions(keys, operations, key, compiled)
	}
	for _, group := range [][]string{in.Routes, in.Widgets, in.Slots, in.Permissions, cfg.Permissions} {
		for _, key := range group {
			keys[key] = true
		}
	}
	return keys, operations
}

func registerResourcePermissions(
	keys map[string]bool, operations map[string]resource.Operation, key string, compiled laravelmodel.Compiled,
) {
	ops := resourceOperations(compiled.Definition())
	if imp, ok := compiled.(laravelmodel.Importable); ok && len(imp.ImportFormats()) != 0 {
		ops = append(ops, resource.Import)
	}
	if exp, ok := compiled.(laravelmodel.Exportable); ok && len(exp.ExportFormats()) != 0 {
		ops = append(ops, resource.Export)
	}
	if actions, ok := compiled.(laravelmodel.ActionExecutable); ok {
		for _, permission := range actions.ActionPermissions() {
			keys[permission] = true
		}
	}
	for _, op := range ops {
		permission := ResourcePermission(key, op)
		keys[permission] = true
		operations[permission] = op
	}
}

func resourceOperations(definition resource.Descriptor) []resource.Operation {
	operations := []resource.Operation{resource.List, resource.Create, resource.Update, resource.Delete}
	if definition.SoftDelete {
		operations = append(operations, resource.Restore)
	}
	return operations
}

func (cfg *Config) superuserPermissions(keys map[string]bool) map[string]bool {
	permissions := map[string]bool{Manage: true}
	d := Decision{policies: cfg.Policies}
	for key := range keys {
		if d.businessPolicy(key) == nil {
			permissions[key] = true
		}
	}
	return permissions
}
