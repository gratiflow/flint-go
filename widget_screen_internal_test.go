package flint

import (
	"context"
	"testing"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

type widgetGrant struct {
	accesscheck.Decision
	generation uint64
}

func (g widgetGrant) Generation() uint64 { return g.generation }

func TestWidgetVisitRechecksAccessContext(t *testing.T) {
	scope := func(user, base, partition string, generation uint64) string {
		ctx := accesscheck.Bind(panelweb.WithBasePath(context.Background(), base), widgetGrant{generation: generation})
		ctx = panel.WithPrincipal(ctx, panel.Principal{Namespace: "staff", Subject: user})
		return panelweb.WidgetVisitScope(panelstore.WithPartition(ctx, partition))
	}
	expected := scope("alice", "/office", "one", 7)
	if expected == "" || expected != scope("alice", "/office", "one", 7) {
		t.Fatal("visit unexpectedly invalidated")
	}
	for _, other := range []string{
		scope("bob", "/office", "one", 7),
		scope("alice", "/admin", "one", 7),
		scope("alice", "/office", "two", 7),
		scope("alice", "/office", "one", 8),
	} {
		if expected == other {
			t.Fatal("restored a visit under a changed access context")
		}
	}
}
