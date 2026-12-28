//nolint:testpackage // Worker-time expiry is checked at the otherwise private transport handoff.
package notifyhub

import (
	"testing"
)

func TestNativeQueueWorker(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	for _, backend := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(backend, func(t *testing.T) {
			checkNativeQueueWorker(t, queueDSN(t, backend))
		})
	}
}
