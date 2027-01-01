package commands_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gratiflow/flint-go/internal/clientbundle"
	"github.com/gratiflow/flint-go/internal/commands"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelregistry"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

func TestDoctorUpgradeExpectations(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("a", 64)
	bundle := clientbundle.Bundle{Manifest: clientbundle.Manifest{
		Client: panelweb.Vue, Contract: clientbundle.Contract, SDKFingerprint: digest,
		SDKVersion: "1.0.0-rc.6", SlugEditor: true, TreePicker: true,
	}}
	s := commands.Snapshot(commands.DoctorConfig{Client: panelweb.Vue}, &panelregistry.Registry{}, bundle,
		map[string]laravelmodel.Compiled{"sellers": doctorSeller{}})
	s.GoModuleVersion = "v1.0.0-rc.6"
	check := func(wantOK bool, args ...string) {
		t.Helper()
		raw, err := runCommand(t, commands.DoctorCommand(s), append([]string{"--json"}, args...)...)
		var report commands.DoctorReport
		if json.Unmarshal([]byte(raw), &report) != nil || report.OK != wantOK || (err == nil) != wantOK {
			t.Fatalf("expected ok=%t for %v, got %v: %s", wantOK, args, err, raw)
		}
		if strings.Join(report.Info.RequiredCapabilities, ",") != "slugEditor" || report.Info.AssetStatus != "legacy" ||
			report.Info.VerifiedAssets != 0 {
			t.Fatalf("incorrect client requirements or inventory: %+v", report.Info)
		}
	}
	check(true, "--expect-go=v1.0.0-rc.6", "--expect-sdk=1.0.0-rc.6", "--expect-fingerprint="+digest,
		"--require-capability=treePicker", "--require-capability=slugEditor")
	for _, mismatch := range []string{
		"--expect-go=v1.0.0-rc.5", "--expect-sdk=1.0.0-rc.5", "--expect-fingerprint=" + strings.Repeat("b", 64),
		"--expect-sdk=", "--require-capability=lazyDetail", "--require-fetch=host:POST:missing", "--require-route=GET:absent",
	} {
		check(false, mismatch)
	}
	check(false, "--expect-sdk=old", "--expect-sdk=1.0.0-rc.6")
	s.SDKFingerprint = ""
	check(false, "--expect-fingerprint="+digest)
	s.Contract--
	check(false)
}

func TestDoctorVerifiedAssetsAndMissingFeatures(t *testing.T) {
	t.Parallel()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("asset")))
	manifest := clientbundle.Manifest{
		Client: panelweb.React, Contract: clientbundle.Contract,
		AssetHashes: map[string]string{"app.js": digest, "style.css": digest},
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{
		"flint-manifest.json": {Data: rawManifest},
		"app.js":              {Data: []byte("asset")}, "style.css": {Data: []byte("asset")},
	}
	bundle, err := clientbundle.Load(panelweb.React, files)
	if err != nil {
		t.Fatal(err)
	}
	cfg := commands.DoctorConfig{Client: panelweb.React, RequiredCapabilities: []string{"externalOperations"}}
	s := commands.Snapshot(cfg, &panelregistry.Registry{}, bundle, map[string]laravelmodel.Compiled{"sellers": doctorSeller{}})
	raw, err := runCommand(t, commands.DoctorCommand(s), "--json")
	var report commands.DoctorReport
	if err == nil || json.Unmarshal([]byte(raw), &report) != nil || report.OK ||
		report.Info.VerifiedAssets != 2 || report.Info.AssetStatus != "verified" ||
		strings.Join(report.Info.RequiredCapabilities, ",") != "externalOperations,slugEditor" {
		t.Fatalf("expected a verified client with missing features: %s", raw)
	}
	files["app.js"].Data = []byte("changed")
	if _, err := clientbundle.Load(panelweb.React, files); err == nil {
		t.Fatal("accepted a stale manifest")
	}
}

type doctorDisplays struct{ laravelmodel.Compiled }

func (doctorDisplays) Definition() resource.Descriptor {
	return resource.Descriptor{Key: "tasks", Fields: []resource.Field{
		{Key: "state", DisplayComponent: "state.detail", IndexComponent: "state.cell"},
	}}
}

func TestDoctorDisplayComponentsAndDerivedNames(t *testing.T) {
	t.Parallel()
	r := panelweb.Route{Method: "GET"}.Name("tasks")
	reg := &panelregistry.Registry{Routes: []panelregistry.RegisteredRoute{
		{Name: "tasks", Route: r}, {Name: "flint.extension.preview.0", Route: r},
	}}
	s := commands.Snapshot(commands.DoctorConfig{Client: panelweb.Vue}, reg,
		clientbundle.Bundle{Manifest: clientbundle.Manifest{Client: panelweb.Vue, Contract: clientbundle.Contract}},
		map[string]laravelmodel.Compiled{"tasks": doctorDisplays{}})
	raw, err := runCommand(t, commands.DoctorCommand(s), "--json", "--require-route=GET:tasks")
	if err == nil || !strings.Contains(raw, "1 named panel route") || !strings.Contains(raw, "state.detail") ||
		!strings.Contains(raw, "state.cell") || !strings.Contains(raw, "required UI component") {
		t.Fatalf("expected one named route and missing renderers: %s", raw)
	}
}

func TestDoctorHostTranslations(t *testing.T) {
	t.Parallel()
	dict := locale.Options{
		Supported: []locale.Spec{{Code: "en"}, {Code: "ru-KZ"}},
		Messages: map[string]map[string]string{
			"en": {"private-key": "Value"}, "ru": {"private-key": " "}, "fr": {"ignored": "other"},
		},
	}
	check := func(want string) {
		t.Helper()
		s := commands.Snapshot(commands.DoctorConfig{Client: panelweb.Vue, Locales: dict},
			&panelregistry.Registry{}, clientbundle.Dev(panelweb.Vue), nil)
		raw, err := runCommand(t, commands.DoctorCommand(s), "--json")
		var report commands.DoctorReport
		if err != nil || json.Unmarshal([]byte(raw), &report) != nil ||
			strings.Contains(raw, "private-key") || report.Info.AssetStatus != "development" {
			t.Fatalf("unexpected report: %v %s", err, raw)
		}
		for _, c := range report.Checks {
			if c.ID == "client.translations" && c.Status == want {
				return
			}
		}
		t.Fatalf("missing translation result %s: %s", want, raw)
	}
	check("warn")
	dict.Messages["ru"]["private-key"] = "Значение"
	check("ok")
	dict.Messages["ru-kz"] = map[string]string{"extra": ""}
	check("warn")
}

func TestDoctorDoesNotReportFallbackAssetsAsInstalled(t *testing.T) {
	t.Parallel()
	cfg := commands.DoctorConfig{Client: panelweb.React, BundleError: "invalid asset hash"}
	s := commands.Snapshot(cfg, &panelregistry.Registry{}, clientbundle.Dev(panelweb.React), nil)
	raw, err := runCommand(t, commands.DoctorCommand(s), "--json")
	if err == nil || !strings.Contains(raw, `"assetStatus": "unavailable"`) || strings.Contains(raw, "slugEditor") ||
		strings.Contains(raw, "flint:dev") || strings.Contains(raw, `"contract": 9`) {
		t.Fatalf("development fallback misreported as a verified client: %s", raw)
	}
}
