package e2etest_test

import (
	"testing"
	"time"

	"github.com/gratiflow/flint-go"
	flintadminauth "github.com/gratiflow/flint-go/adminauth"
)

func TestLocalSessionDeadlines(t *testing.T) {
	const rememberLife = 4 * 24 * time.Hour
	for _, backend := range sessionDatabases() {
		t.Run(backend.name, func(t *testing.T) {
			panel := flint.New(flint.Config{}, flintadminauth.Module(flintadminauth.Config{
				Security: flintadminauth.SecurityConfig{RememberDuration: rememberLife},
			}))
			verifyLocalSessionDeadlines(t, startPolicyBrowser(t, backend.options(t, panel), true), rememberLife)
		})
	}
}
