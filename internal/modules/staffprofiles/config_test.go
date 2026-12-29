package staffprofiles_test

import (
	"context"
	"strings"
	"testing"

	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/profile"
)

var reservedCredentialFields = []string{
	"email", "password", "mfa", "roles", "owner",
	"permissions", "security_version", "principal", "id",
}

func TestStaffProfilesRejectReservedCredentialFields(t *testing.T) {
	base := profile.StaffOptions{
		List: func(context.Context, panel.Principal, profile.StaffListQuery) (profile.StaffListPage, error) {
			panic("unexpected list")
		},
		Authorize: func(context.Context, panel.Principal, string) (profile.StaffFieldGrants, error) {
			panic("unexpected authorization")
		},
		Load: func(context.Context, panel.Principal, string, []string) (profile.StaffRecord, error) {
			panic("unexpected load")
		},
		Save: func(context.Context, panel.Principal, string, profile.StaffSaveInput) (profile.StaffSaveResult, error) {
			panic("unexpected save")
		},
	}
	for _, reserved := range reservedCredentialFields {
		t.Run(reserved, func(t *testing.T) {
			opts := base
			opts.Fields = []profile.Field{{Key: "job_title", Label: "Job title"}, {Key: reserved, Label: "Forbidden"}}
			validate := panelweb.ModuleBeforeCompile(profile.StaffModule(opts))
			if validate == nil {
				t.Fatal("staff profiles did not register startup validation")
			}
			err := validate(nil)
			if err == nil || !strings.Contains(err.Error(), "reserved") || !strings.Contains(err.Error(), reserved) {
				t.Fatalf("expected reserved field error for %q: %v", reserved, err)
			}
		})
	}
}
