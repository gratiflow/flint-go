package flint_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

	audit "github.com/assurrussa/laravel-go-audit"
	excel "github.com/assurrussa/laravel-go-excel"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/history"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type literalParityItem struct {
	ID       int64
	Revision int64
	Code     string
	Name     string
}

func (literalParityItem) TableName() string { return "literal_parity_items" }

func TestPublicOptionLiteralsAndFactoriesParity(t *testing.T) {
	t.Parallel()

	allow := func(context.Context, resource.Operation, *literalParityItem) error { return nil }
	scope := func(_ context.Context, q *model.Builder[literalParityItem]) *model.Builder[literalParityItem] {
		return q
	}
	allowOp := func(context.Context) error { return nil }

	baseFields := []flint.Field{
		fields.Integer("id", "ID"),
		fields.Text("code", "Code", fields.Editable(), fields.Required()),
		fields.Text("name", "Name", fields.Editable(), fields.Required()),
	}

	factoryReg := flint.Model[literalParityItem](flint.Resource[literalParityItem]{
		Key:         "items-factory",
		Title:       "Items Factory",
		Concurrency: flint.Concurrency{RevisionColumn: "revision"},
		Fields:      baseFields,
		Scope:       scope,
		Authorize:   allow,
		Export:      operations.Export[literalParityItem]().Fields("id", "code", "name").Formats(excel.CSV).Authorize(allowOp),
		Import: operations.Import[literalParityItem]().
			Fields("code", "name").MatchBy("code").AllowCreate().Formats(excel.CSV).Authorize(allowOp),
		History: history.For[literalParityItem](),
	})

	literalReg := flint.Model[literalParityItem](flint.Resource[literalParityItem]{
		Key:         "items-literal",
		Title:       "Items Literal",
		Concurrency: flint.Concurrency{RevisionColumn: "revision"},
		Fields:      baseFields,
		Scope:       scope,
		Authorize:   allow,
		Export: (&operations.ExportOptions[literalParityItem]{}).
			Fields("id", "code", "name").Formats(excel.CSV).Authorize(allowOp),
		Import: (&operations.ImportOptions[literalParityItem]{}).
			Fields("code", "name").MatchBy("code").AllowCreate().Formats(excel.CSV).Authorize(allowOp),
		History: &history.Options[literalParityItem]{},
	})

	journal := audit.New(audit.Config{
		Prefix:    "lit_audit_",
		Authorize: func(context.Context, audit.Entry) error { return nil },
	})

	panel := flint.New(flint.Config{
		ClientFS: twoFactorClientFS(t),
		Journal:  journal,
		ResolvePrincipal: func(*web.Request) (flint.Principal, bool, error) {
			return flint.Principal{Namespace: "staff", Subject: "1"}, true, nil
		},
		Authorize: func(context.Context, flint.Principal) error { return nil },
	}, flint.CRUD(factoryReg, literalReg))

	migrations := append(journal.Migrations(), db.Migration{
		Name: "2026_12_27_000001_create_literal_parity_items",
		Run: func(ctx context.Context) error {
			return schema.Create(ctx, "literal_parity_items", func(b *schema.Blueprint) {
				b.ID()
				b.BigInteger("revision").Default(1)
				b.String("code").Unique()
				b.String("name")
			})
		},
	})

	client := laraveltest.New(t, laravel.Options{
		Env: config.NewEnv(map[string]string{
			"APP_NAME":     "Flint Parity Test",
			"APP_ENV":      "testing",
			"APP_KEY":      crypt.GenerateKey(crypt.AES256CBC),
			"APP_URL":      "http://127.0.0.1",
			"DATABASE_URL": "sqlite::memory:",
		}),
		Packages:   []laravel.Package{panel},
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations,
	})
	client.Command("migrate --force").AssertSuccessful()
	const seedSQL = `INSERT INTO literal_parity_items (id, revision, code, name) VALUES (1, 1, 'SKU-1', 'Widget')`
	if _, err := db.Exec(client.Context(), seedSQL); err != nil {
		t.Fatal(err)
	}

	// 1. Both factory and literal Export routes return identical CSV payloads.
	form := url.Values{"format": {"csv"}}
	factoryResp := client.Post("/admin/items-factory/export", form).AssertStatus(http.StatusOK)
	literalResp := client.Post("/admin/items-literal/export", form).AssertStatus(http.StatusOK)
	if factoryResp.Body != literalResp.Body || !strings.Contains(literalResp.Body, "SKU-1") {
		t.Fatalf("public export mismatch:\nfactory=%q\nliteral=%q", factoryResp.Body, literalResp.Body)
	}

	// 2. Both factory and literal Import routes accept multipart CSV preview identically.
	postImportCSV := func(path, csvContent string) (createCount, errorCount int) {
		t.Helper()
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		if err := w.WriteField("format", "csv"); err != nil {
			t.Fatal(err)
		}
		part, err := w.CreateFormFile("file", "items.csv")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(csvContent)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		resp := client.WithHeader("Accept", "application/json").
			PostBody(path, w.FormDataContentType(), body.Bytes()).
			AssertStatus(http.StatusOK)
		var decoded struct {
			Create     int `json:"create"`
			ErrorCount int `json:"errorCount"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &decoded); err != nil {
			t.Fatalf("decode import preview for %s: %v (%s)", path, err, resp.Body)
		}
		return decoded.Create, decoded.ErrorCount
	}
	csvBody := "code,name\nSKU-2,Gadget\n"
	fCreate, fErrs := postImportCSV("/admin/items-factory/import/preview", csvBody)
	lCreate, lErrs := postImportCSV("/admin/items-literal/import/preview", csvBody)
	if fCreate != 1 || fErrs != 0 || lCreate != 1 || lErrs != 0 {
		t.Fatalf("public import preview mismatch: factory=(%d,%d) literal=(%d,%d)", fCreate, fErrs, lCreate, lErrs)
	}

	// 3. Both factory history.For[T]() and bare &history.Options[T]{} record identical metadata-only audit entries.
	for _, key := range []string{"items-factory", "items-literal"} {
		client.WithHeader("Accept", "application/json").
			PostJSON("/admin/"+key, map[string]any{
				"values": map[string]any{"code": "SKU-" + key, "name": "Sprocket"},
			}).
			AssertStatus(http.StatusOK)
		page, err := journal.List(client.Context(), audit.Filter{Resource: key, Kind: audit.Created, Snapshots: true})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].Kind != audit.Created || len(page.Entries[0].After) != 0 {
			t.Fatalf("public history journal for %s = %+v, err = %v", key, page.Entries, err)
		}
	}
}
