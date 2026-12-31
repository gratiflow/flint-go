package flint

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

type widgetGrant struct {
	accesscheck.Decision
	generation uint64
}

func (g widgetGrant) Generation() uint64 { return g.generation }

type widgetListModel struct {
	laravelmodel.Compiled
}

func (widgetListModel) Authorize(ctx context.Context, op resource.Operation) error {
	actor, ok := panel.PrincipalFrom(ctx)
	if !ok || actor.Subject != "alice" || op != resource.List {
		return resource.ErrForbidden
	}
	return nil
}

func TestWidgetJobRechecksPageAndListAccess(t *testing.T) {
	screen := &widgetScreen{}
	group := &pageWidget{screen: screen}
	grid := &pageWidget{screen: screen, parent: group, model: widgetListModel{}}
	policy := widgetJobPolicy("/desk/_widgets/orders", grid.authorize)
	alice := panel.WithPrincipal(t.Context(), panel.Principal{Namespace: "staff", Subject: "alice"})
	if err := policy(alice); err != nil {
		t.Fatal(err)
	}
	// A download may carry the original request but a different current actor.
	req := web.NewRequest(httptest.NewRequestWithContext(alice, http.MethodGet, "/download", nil)).WithContext(alice)
	if err := policy(panelweb.WithRequest(alice, req)); err != nil {
		t.Fatalf("authorized download: %v", err)
	}
	bob := panel.WithPrincipal(t.Context(), panel.Principal{Namespace: "staff", Subject: "bob"})
	if err := policy(panelweb.WithRequest(bob, req)); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("download reused the original actor: %v", err)
	}
	denied := errors.New("access revoked")
	revoke := func(*web.Request) error { return denied }
	for _, tc := range []struct {
		name string
		rule *func(*web.Request) error
	}{
		{"page", &screen.document.Authorize},
		{"group", &group.declaration.Authorize},
		{"widget", &grid.declaration.Authorize},
		{"list", &grid.list.Authorize},
	} {
		*tc.rule = revoke
		if err := policy(alice); !errors.Is(err, denied) {
			t.Errorf("%s policy was not enforced: %v", tc.name, err)
		}
		*tc.rule = nil
	}
	for _, feature := range []*string{&screen.document.Feature, &group.declaration.Feature, &grid.list.Feature} {
		*feature = "disabled-orders"
		if err := policy(alice); !errors.Is(err, resource.ErrNotFound) {
			t.Errorf("disabled feature exposed the widget: %v", err)
		}
		*feature = ""
	}
}

type widgetCommandModel struct {
	widgetListModel
	laravelmodel.CollectionActionExecutable
	actions []laravelmodel.CollectionActionInfo
	err     error
}

func (m *widgetCommandModel) AuthorizedCollectionActions(context.Context) ([]laravelmodel.CollectionActionInfo, error) {
	return m.actions, m.err
}

func TestCommandWidgetRequiresOneAuthorizedAction(t *testing.T) {
	ctx := panel.WithPrincipal(t.Context(), panel.Principal{Namespace: "staff", Subject: "alice"})
	req := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, "/desk", nil)).WithContext(ctx)
	command := &pageWidget{screen: &widgetScreen{}, model: widgetListModel{}}
	command.declaration.Kind = panelweb.CommandWidget
	if err := command.authorize(req); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("command without an executor: %v", err)
	}
	model := &widgetCommandModel{}
	command.model = model
	for _, count := range []int{0, 1, 2} {
		model.actions = make([]laravelmodel.CollectionActionInfo, count)
		want := resource.ErrForbidden
		if count == 1 {
			want = nil
		}
		if err := command.authorize(req); !errors.Is(err, want) {
			t.Errorf("%d authorized actions: got %v, want %v", count, err, want)
		}
	}
	model.err = errors.New("action policy unavailable")
	if err := command.authorize(req); !errors.Is(err, model.err) {
		t.Fatalf("action policy failure: %v", err)
	}
}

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
