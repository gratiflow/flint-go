//go:build !flintfast

package bootstrap_test

import (
	"slices"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/examples/starter/bootstrap"
	"github.com/gratiflow/flint-go/monitor"
)

func TestStarterHealthMonitorOptInRegistersPermission(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag string
		want bool
	}{
		{name: "default off", flag: "", want: false},
		{name: "enabled", flag: "true", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{
				"APP_ENV":                "local",
				"APP_URL":                "https://panel.example.test",
				"APP_BASE_PATH":          t.TempDir(),
				"APP_KEY":                crypt.GenerateKey(crypt.AES256CBC),
				"DATABASE_URL":           "sqlite::memory:",
				"SESSION_DRIVER":         "database",
				"QUEUE_CONNECTION":       "database",
				"FLINT_INDEPENDENT_AUTH": "true",
				"FLINT_ACCESS":           "true",
			}
			if tc.flag != "" {
				values["FLINT_HEALTH_MONITOR"] = tc.flag
			}
			options, panel := bootstrap.Build(config.NewEnv(values), bootstrap.DemoVideo{})
			laraveltest.New(t, options)

			got := slices.Contains(panel.Access().Permissions(), monitor.HealthView)
			if got != tc.want {
				t.Fatalf("permission %s registered = %t, want %t", monitor.HealthView, got, tc.want)
			}
		})
	}
}
