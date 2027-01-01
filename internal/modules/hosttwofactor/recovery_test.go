package hosttwofactor //nolint:testpackage // Exercise the configured link boundary.

import "testing"

func TestHostRecoveryPath(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"", "//other.test/x", "https://other.test/x", "javascript:alert(1)", "relative",
		"/recover?token=a", "/recover#proof", "/%2Foutside", "/\\outside",
	} {
		if recoveryPath(path) != "" {
			t.Errorf("unexpected recovery destination %q", path)
		}
	}
	if recoveryPath("/site/account/recovery") != "/site/account/recovery" {
		t.Fatal("local host route rejected")
	}
}
