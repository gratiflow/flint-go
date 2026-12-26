package monitor

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	// HealthView permits reading the service health page and dashboard widget.
	HealthView           = "health:view"
	HealthPage           = "Flint/Monitor/Health"
	healthModuleID       = "flint.health"
	healthPath           = "/health"
	defaultHealthTimeout = 3 * time.Second
	healthSourceLimit    = 24
)

// HealthStatus classifies one check reading.
type HealthStatus string

const (
	HealthOK      HealthStatus = "ok"
	HealthWarning HealthStatus = "warning"
	HealthFailed  HealthStatus = "failed"
	HealthSkipped HealthStatus = "skipped"
)

// HealthCheckResult is one service or background worker health reading.
type HealthCheckResult struct {
	Name      string
	Label     string
	Status    HealthStatus
	Summary   string
	CheckedAt time.Time
}

// HealthSource produces one or more health readings from a host dependency,
// worker heartbeat, scheduler heartbeat, or external integration.
type HealthSource struct {
	ID    string
	Title string
	Read  func(context.Context) ([]HealthCheckResult, error)
}

// HealthConfig configures the built-in read-only service health module.
type HealthConfig struct {
	Title         string
	Titles        map[string]string
	DisableWidget bool
	Timeout       time.Duration
	Sources       []HealthSource
}

// HealthModule exposes a read-only service health page and optional dashboard
// monitor widget without depending on any third-party health package.
func HealthModule(cfg HealthConfig) panelweb.Module {
	sources := slices.Clone(cfg.Sources)
	title := strings.TrimSpace(cfg.Title)
	if title == "" {
		title = "Service health"
	}
	titles := maps.Clone(cfg.Titles)
	if titles == nil {
		titles = map[string]string{"ru": "Состояние служб"}
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = defaultHealthTimeout
	}
	module := panelweb.Module{
		ID:    healthModuleID,
		Pages: []string{HealthPage},
		Validate: func() error {
			return validateHealthConfig(timeout, sources)
		},
		Navigation: []panelweb.Navigation{{
			ID:        healthModuleID,
			Path:      healthPath,
			Title:     title,
			Titles:    titles,
			Parent:    panelweb.HomeDestination,
			Order:     88,
			Authorize: canViewHealth,
		}},
		Routes: []panelweb.Route{{
			Method:      http.MethodGet,
			Path:        healthPath,
			Destination: healthModuleID,
			Permission:  HealthView,
			Page:        HealthPage,
			Handler: func(r *web.Request) *web.Response {
				return healthPage(r, title, timeout, sources)
			},
		}},
	}
	if !cfg.DisableWidget {
		module.Widgets = []panelweb.DashboardWidget{healthDashboardWidget(title, titles, timeout, sources)}
	}
	return module
}

func healthDashboardWidget(
	title string, titles map[string]string, timeout time.Duration, sources []HealthSource,
) panelweb.DashboardWidget {
	return panelweb.DashboardWidget{
		Key:        healthModuleID,
		Title:      title,
		Titles:     maps.Clone(titles),
		Kind:       panelweb.MonitorWidget,
		Span:       6,
		Permission: HealthView,
		Load: func(r *web.Request) (panelweb.WidgetData, error) {
			return loadHealthWidget(r, timeout, sources)
		},
	}
}

func loadHealthWidget(r *web.Request, timeout time.Duration, sources []HealthSource) (panelweb.WidgetData, error) {
	if r != nil && r.Request != nil {
		if _, err := panelweb.VerifiedPrincipal(r.Context()); err != nil {
			return panelweb.WidgetData{}, resource.ErrForbidden
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	readings := collectHealthReadings(ctx, sources)
	items := make([]panelweb.WidgetItem, 0, len(readings))
	for _, item := range readings {
		label := item.Label
		if label == "" {
			label = item.Name
		}
		val := strings.ToUpper(string(item.Status))
		if item.Summary != "" {
			val = item.Summary
		}
		var score int64
		if item.Status == HealthOK {
			score = 1
		}
		items = append(items, panelweb.WidgetItem{
			Label:       label,
			Value:       score,
			Detail:      val,
			Destination: healthModuleID,
		})
	}
	return panelweb.WidgetData{Items: items}, nil
}

func validateHealthConfig(timeout time.Duration, sources []HealthSource) error {
	if timeout < 0 {
		return errors.New("health monitoring timeout must not be negative")
	}
	if len(sources) == 0 || len(sources) > healthSourceLimit {
		return errors.New("health monitoring requires between one and twenty-four health sources")
	}
	seen := make(map[string]bool, len(sources))
	for _, src := range sources {
		id := strings.TrimSpace(src.ID)
		if id == "" || src.Read == nil || seen[id] {
			return errors.New("health monitoring sources require a unique ID and a Read callback")
		}
		seen[id] = true
	}
	return nil
}

func canViewHealth(r *web.Request) error {
	decision := accesscheck.From(r.Context())
	if decision == nil {
		return resource.ErrForbidden
	}
	err := decision.Check(r.Context(), HealthView)
	if errors.Is(err, rbac.ErrDenied) {
		return resource.ErrForbidden
	}
	return err
}

func healthPage(r *web.Request, title string, timeout time.Duration, sources []HealthSource) *web.Response {
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	readings := collectHealthReadings(ctx, sources)
	s := screen{
		Title:       cell{Text: title},
		Description: "Service and background process checks.",
		Columns:     []string{"Check", statusKey, "Summary", "Checked at"},
		Empty:       "No health checks reported.",
		Rows:        make([][]cell, 0, len(readings)),
	}
	for _, reading := range readings {
		label := strings.TrimSpace(reading.Label)
		if label == "" {
			label = reading.Name
		}
		var checked cell
		if !reading.CheckedAt.IsZero() {
			checked = cell{Time: reading.CheckedAt.UTC().Format(time.RFC3339), LocalTime: true}
		}
		s.Rows = append(s.Rows, []cell{
			{Text: label},
			statusCell(string(reading.Status)),
			{Text: reading.Summary},
			checked,
		})
	}
	return render(HealthPage, s)
}

func collectHealthReadings(ctx context.Context, sources []HealthSource) []HealthCheckResult {
	out := make([]HealthCheckResult, 0, len(sources))
	for _, src := range sources {
		if ctx.Err() != nil {
			out = append(out, HealthCheckResult{
				Name:    src.ID,
				Label:   fallbackHealthTitle(src),
				Status:  HealthFailed,
				Summary: "Check timed out",
			})
			continue
		}
		results, err := src.Read(ctx)
		if err != nil {
			out = append(out, HealthCheckResult{
				Name:    src.ID,
				Label:   fallbackHealthTitle(src),
				Status:  HealthFailed,
				Summary: "Check failed",
			})
			continue
		}
		for _, res := range results {
			if res.Name == "" {
				res.Name = src.ID
			}
			if res.Label == "" {
				res.Label = res.Name
			}
			if res.Status == "" {
				res.Status = HealthOK
			}
			out = append(out, res)
		}
	}
	return out
}

func fallbackHealthTitle(src HealthSource) string {
	if strings.TrimSpace(src.Title) != "" {
		return src.Title
	}
	return src.ID
}
