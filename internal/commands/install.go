package commands

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"

	laravel "go.laravel.com"
	"go.laravel.com/console"

	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	presetMinimal = "minimal"
	presetBase    = "base"
	presetFull    = "full"
)

// InstallConfig configures standalone or Artisan Flint panel scaffolding.
type InstallConfig struct {
	Client   string
	Auth     string
	Preset   string
	BasePath string
	Dir      string
	Package  string
	UI       bool
	Force    bool
}

type installCommand struct {
	defaultClient string
	scaffoldFiles fs.FS
	cfg           InstallConfig
}

type installTemplateData struct {
	Package     string
	Client      string
	ClientConst string
	BasePath    string
	Preset      string
	Independent bool
	CustomUI    bool
	UIDir       string
}

var installGoTemplate = template.Must(template.New("install-go").Parse(`package {{.Package}}

import (
{{if not .Independent}}	"context"
{{if eq .Preset "full"}}	"errors"
{{end}}{{end}}{{if .CustomUI}}	"os"

	"go.laravel.com/vite"
{{end}}
	"github.com/gratiflow/flint-go"{{if or (and .Independent (eq .Preset "minimal")) (and (not .Independent) (eq .Preset "full"))}}
	"github.com/gratiflow/flint-go/access"{{end}}{{if and .Independent (eq .Preset "minimal")}}
	"github.com/gratiflow/flint-go/adminauth"{{end}}{{if not .CustomUI}}
	flintassets "github.com/gratiflow/flint-go-assets/{{.Client}}"{{end}}
)

{{if .Independent -}}
// NewPanel assembles a Flint administrative panel with independent admin
// accounts, sessions, and built-in RBAC. Start HTTP servers with panel.Run(opts).
func NewPanel(modules ...flint.Module) *flint.Panel {
{{if eq .Preset "minimal" -}}
	base := append(flint.Shell(
		adminauth.Module(adminauth.Config{}),
		access.Module(access.Config{}),
	), modules...)
{{else if eq .Preset "full" -}}
	base := flint.FullModules(
		flint.WithIndependentAuth(),
		flint.WithModules(modules...),
	)
{{else -}}
	base := flint.BaseModules(
		flint.WithIndependentAuth(),
		flint.WithModules(modules...),
	)
{{end -}}
	return flint.New(flint.Config{
		Client:   flint.{{.ClientConst}},
		BasePath: {{printf "%q" .BasePath}},
{{if .CustomUI}}		ClientFS: os.DirFS({{printf "%q" (printf "%s/dist" .UIDir)}}),
		Vite:     vite.New({{printf "%q" .UIDir}}),
{{else}}		ClientFS: flintassets.FS(),
{{end}}	}, base...)
}
{{else if eq .Preset "full" -}}
// NewPanel assembles the Flint administrative panel with built-in Access RBAC
// and operational modules on top of your existing Laravel Go host login.
// Start HTTP servers with panel.Run(options) (or panel.InstallOptions +
// panel.RunServerRuntime) so Access and operational runtimes boot.
func NewPanel(
	authorize func(context.Context, flint.Principal) error,
	verifyBootstrapTarget func(context.Context, flint.Principal) error,
	modules ...flint.Module,
) *flint.Panel {
	base := flint.FullModules(
		flint.WithAccess(access.Config{
			Policies: &access.Policies{
				Admission: func(
					ctx context.Context, req access.AdmissionRequest, view access.SnapshotView,
				) (access.AdmissionDecision, error) {
					if authorize == nil {
						return access.AdmissionDecision{}, nil
					}
					if err := authorize(ctx, req.Principal); err != nil {
						if errors.Is(err, flint.ErrForbidden) {
							return access.AdmissionDecision{}, nil
						}
						return access.AdmissionDecision{}, err
					}
					member, err := view.Member()
					return access.AdmissionDecision{Allowed: member}, err
				},
			},
			VerifyBootstrapTarget: verifyBootstrapTarget,
		}),
		flint.WithModules(modules...),
	)
	return flint.New(flint.Config{
		Client:   flint.{{.ClientConst}},
		BasePath: {{printf "%q" .BasePath}},
{{if .CustomUI}}		ClientFS: os.DirFS({{printf "%q" (printf "%s/dist" .UIDir)}}),
		Vite:     vite.New({{printf "%q" .UIDir}}),
{{else}}		ClientFS: flintassets.FS(),
{{end}}	}, base...)
}
{{else -}}
// NewPanel assembles the Flint administrative panel for this Laravel Go application.
{{if eq .Preset "base" -}}
// Global branding (ProjectAppearance) stays read-only until you explicitly pass
// flint.WithAppearancePolicy(canManageBrand).
{{end -}}
func NewPanel(authorize func(context.Context, flint.Principal) error, modules ...flint.Module) *flint.Panel {
{{if eq .Preset "minimal" -}}
	base := append(flint.Shell(), modules...)
{{else -}}
	base := flint.BaseModules(
		flint.WithModules(modules...),
	)
{{end -}}
	return flint.New(flint.Config{
		Client:    flint.{{.ClientConst}},
		BasePath:  {{printf "%q" .BasePath}},
{{if .CustomUI}}		ClientFS:  os.DirFS({{printf "%q" (printf "%s/dist" .UIDir)}}),
		Vite:      vite.New({{printf "%q" .UIDir}}),
{{else}}		ClientFS:  flintassets.FS(),
{{end}}		Authorize: authorize,
	}, base...)
}
{{end -}}
`))

// InstallCommand returns the flint:install onboarding command.
func InstallCommand(defaultClient panelweb.Client, scaffoldFiles fs.FS) laravel.Command {
	return &installCommand{defaultClient: string(defaultClient), scaffoldFiles: scaffoldFiles}
}

func (*installCommand) Name() string { return "flint:install" }

func (*installCommand) Description() string {
	return "Scaffold a Flint panel entry file and optional Vite + npm UI workspace."
}

func (c *installCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&c.cfg.Client, "client", "", "UI stack: react or vue (defaults to configured panel client)")
	flags.StringVar(&c.cfg.Auth, "auth", authHost, "Authentication mode: host or independent")
	flags.StringVar(&c.cfg.Preset, "preset", presetBase, "Module preset: minimal, base or full")
	flags.StringVar(&c.cfg.BasePath, "base-path", panelweb.PanelPath, "Panel mount path prefix")
	flags.StringVar(&c.cfg.Dir, "dir", "internal/panel", "Output directory for panel.go")
	flags.StringVar(&c.cfg.Package, "pkg", "", "Go package name (defaults to directory basename)")
	flags.BoolVar(&c.cfg.UI, "ui", false, "Also prepare flint-ui/<client> for custom pages, fields, cells, widgets and Vite HMR")
	flags.BoolVar(&c.cfg.Force, "force", false, "Overwrite existing generated files")
}

func (c *installCommand) Run(ctx context.Context, output *console.Console) error {
	cfg := c.cfg
	if strings.TrimSpace(cfg.Client) == "" {
		cfg.Client = c.defaultClient
	}
	lines, err := RunInstall(ctx, cfg, c.scaffoldFiles)
	if err != nil {
		return err
	}
	for _, line := range lines {
		output.Line(line)
	}
	return nil
}

// RunInstall materializes a starter panel.go file and optional UI workspace.
// It is shared between the standalone cmd/flint CLI and Artisan flint:install.
func RunInstall(ctx context.Context, cfg InstallConfig, scaffoldFiles fs.FS) ([]string, error) {
	client, err := resolveClient(cfg.Client, ClientReact)
	if err != nil {
		return nil, err
	}
	authMode := strings.ToLower(strings.TrimSpace(cfg.Auth))
	if authMode == "" {
		authMode = authHost
	}
	if authMode != authHost && authMode != "independent" {
		return nil, fmt.Errorf("flint: --auth must be host or independent (got %q)", cfg.Auth)
	}
	preset := strings.ToLower(strings.TrimSpace(cfg.Preset))
	if preset == "" {
		preset = presetBase
	}
	if preset != presetMinimal && preset != presetBase && preset != presetFull {
		return nil, fmt.Errorf("flint: --preset must be minimal, base or full (got %q)", cfg.Preset)
	}
	basePath := strings.TrimSpace(cfg.BasePath)
	if basePath == "" {
		basePath = panelweb.PanelPath
	}
	if !strings.HasPrefix(basePath, "/") {
		return nil, fmt.Errorf("flint: --base-path %q must start with '/'", basePath)
	}
	dir := strings.TrimSpace(cfg.Dir)
	if dir == "" {
		dir = "internal/panel"
	}
	pkg, err := resolvePackageName(dir, cfg.Package)
	if err != nil {
		return nil, err
	}

	clientConst := "React"
	if client == ClientVue {
		clientConst = "Vue"
	}
	uiDir := path.Join(scaffoldDirectory, client)
	independent := authMode == "independent"
	data := installTemplateData{
		Package:     pkg,
		Client:      client,
		ClientConst: clientConst,
		BasePath:    basePath,
		Preset:      preset,
		Independent: independent,
		CustomUI:    cfg.UI,
		UIDir:       uiDir,
	}

	var buf bytes.Buffer
	if err := installGoTemplate.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("flint: render panel template: %w", err)
	}

	var lines []string
	target := generatedFile{dir: dir, name: "panel.go", data: buf.Bytes()}
	panelExists := false
	if _, statErr := os.Stat(filepath.FromSlash(target.path())); statErr == nil {
		panelExists = true
	}

	if cfg.UI && panelExists && !cfg.Force {
		lines = append(lines, "Kept existing "+target.path()+" (pass --force to overwrite).")
	} else {
		if err := writeGeneratedFiles(cfg.Force, target); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return nil, fmt.Errorf("%w (pass --force to overwrite)", err)
			}
			return nil, err
		}
		lines = append(lines, "Created "+target.path())
	}

	if cfg.UI {
		if err := PrepareUI(ctx, panelweb.Client(client), scaffoldFiles); err != nil {
			return nil, err
		}
		lines = append(lines,
			"Prepared "+uiDir+".",
			"Next steps:",
			"  1. cd "+uiDir+" && npm install",
		)
		lines = append(lines, installNextSteps(pkg, preset, independent, uiDir, true)...)
		return lines, nil
	}

	lines = append(lines,
		"Next steps:",
		"  1. "+assetsInstallCommand(currentFlintVersion()),
	)
	lines = append(lines, installNextSteps(pkg, preset, independent, "", false)...)
	return lines, nil
}

func installNextSteps(pkg, preset string, independent bool, uiDir string, customUI bool) []string {
	var steps []string
	step := 2
	add := func(text string) {
		steps = append(steps, fmt.Sprintf("  %d. %s", step, text))
		step++
	}
	switch {
	case independent:
		add("Start the app with " + pkg + ".NewPanel().Run(options) so Access and IndependentAuth runtimes boot")
		add("export DATABASE_URL=sqlite:./panel.sqlite && go run . migrate && go run . flint:admin:create owner@example.com")
	case preset == presetFull:
		add("Start the app with " + pkg + ".NewPanel(authorize, verifyManager).Run(options) so Access and operational runtimes boot")
		add("export DATABASE_URL=sqlite:./panel.sqlite && go run . migrate && " +
			"go run . flint:admin:access:bootstrap laravel <staff-user-id>")
	case preset == presetBase:
		add("Start the app with " + pkg + ".NewPanel(authorize).Run(options) (or panel.InstallOptions + panel.RunServerRuntime)")
		add("export DATABASE_URL=sqlite:./panel.sqlite && go run . migrate")
	default:
		add("Start the app with " + pkg + ".NewPanel(authorize).Run(options) (or register it in laravel.Options.Packages)")
	}
	if customUI {
		add("Local HMR: APP_ENV=local go run . serve  &  npm --prefix " + uiDir + " run dev")
		add("Production build: npm --prefix " + uiDir + " run build")
	} else {
		add("Start HTTP server: go run . serve")
	}
	add("Verify wiring: go run . flint:doctor")
	return steps
}
