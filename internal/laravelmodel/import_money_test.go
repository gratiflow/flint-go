package laravelmodel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	audit "github.com/assurrussa/laravel-go-audit"
	excel "github.com/assurrussa/laravel-go-excel"
	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type moneyLedgerEntry struct {
	ID        int64      `db:"id"`
	Code      string     `db:"code"`
	Currency  string     `db:"currency"`
	Amount    int64      `db:"amount"`
	Note      string     `db:"note"`
	Revision  int64      `db:"revision"`
	DeletedAt *time.Time `db:"deleted_at"`
}

func (moneyLedgerEntry) TableName() string { return "money_ledger_entries" }

var (
	ledgerHookMu  sync.Mutex
	ledgerModelEv []string
)

func recordLedgerModelHook(ev string) {
	ledgerHookMu.Lock()
	ledgerModelEv = append(ledgerModelEv, ev)
	ledgerHookMu.Unlock()
}

func resetLedgerModelHooks() []string {
	ledgerHookMu.Lock()
	defer ledgerHookMu.Unlock()
	out := slices.Clone(ledgerModelEv)
	ledgerModelEv = nil
	return out
}

func (e *moneyLedgerEntry) Updating(context.Context, db.Values) error {
	recordLedgerModelHook("updating:" + e.Code)
	return nil
}

func (e *moneyLedgerEntry) Deleting(context.Context) error {
	recordLedgerModelHook("deleting:" + e.Code)
	return nil
}

func moneyLedgerApp(t *testing.T) (*laraveltest.Client, *audit.Journal) {
	t.Helper()
	key := crypt.GenerateKey(crypt.AES256CBC)
	journal := audit.New(audit.Config{
		Authorize: func(context.Context, audit.Entry) error { return nil },
	})
	migrations := append(
		slices.Clone(journal.Migrations()),
		importing.Migration(),
	)
	for i := range migrations {
		m := migrations[i]
		migrations[i].Run = func(ctx context.Context) error {
			return m.Run(panelstore.WithPrefix(ctx, "flint_"))
		}
	}
	migrations = append(migrations, db.Migration{
		Name: "2026_12_27_000001_create_money_ledger_entries",
		Run: func(ctx context.Context) error {
			return schema.Create(ctx, "money_ledger_entries", func(tb *schema.Blueprint) {
				tb.ID()
				tb.String("code").Unique()
				tb.String("currency")
				tb.BigInteger("amount")
				tb.String("note").Default("")
				tb.BigInteger("revision").Default(1)
				tb.Timestamp("deleted_at").Nullable()
			})
		},
	})
	app := laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations,
	}, laraveltest.Env(map[string]string{
		"DATABASE_URL": "sqlite:" + filepath.Join(t.TempDir(), "money.sqlite"),
		"APP_KEY":      key,
	}))
	app.Command("migrate --force").AssertSuccessful()
	return app, journal
}

func moneyLedgerContext(ctx context.Context, journal *audit.Journal) context.Context {
	actor := panel.Principal{Namespace: "staff", Subject: "1"}
	ctx = panelstore.WithPrefix(ctx, "flint_")
	ctx = panel.WithPrincipal(ctx, actor)
	ctx = accesscheck.Bind(ctx, exportGrants{
		"resource.ledger.list":         {{}},
		"resource.ledger.create":       {{}},
		"resource.ledger.update":       {{}},
		"resource.ledger.delete":       {{}},
		"resource.ledger.restore":      {{}},
		"resource.ledger.force_delete": {{}},
		"resource.ledger.import":       {{}},
	})
	return laravelmodel.WithJournal(ctx, journal, audit.Actor{Namespace: actor.Namespace, Subject: actor.Subject}, "http")
}

func moneyLedgerDefinition() resource.Definition[moneyLedgerEntry] {
	return resource.Definition[moneyLedgerEntry]{
		Key:         "ledger",
		Title:       "Ledger",
		SoftDelete:  true,
		ForceDelete: true,
		Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{
			fields.Integer("id", "ID"),
			fields.Text("code", "Code", fields.Editable(), fields.Required()),
			fields.Text("currency", "Currency", fields.Editable(), fields.Required()),
			fields.MoneyMinor("amount", "Amount", fields.CurrencyColumn("currency"), fields.Editable(), fields.Required()),
			fields.Text("note", "Note", fields.Editable()),
		},
	}
}

func buildXLSXBuffer(ctx context.Context, t *testing.T, headers []string, rows [][]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	seq := func(yield func(excel.Row, error) bool) {
		for _, r := range rows {
			row := make(excel.Row, len(r))
			for i, v := range r {
				row[i] = v
			}
			if !yield(row, nil) {
				return
			}
		}
	}
	if err := excel.WriteWithOptions(ctx, &buf, excel.XLSX, headers, excel.FormatOptions{}, seq); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMoneyMinorDynamicCurrencyImportCSVAndXLSX(t *testing.T) {
	t.Parallel()

	// Registration MUST reject DecimalMoney on a CurrencyColumn field when CurrencyColumn is omitted from Import.Fields.
	badDef := moneyLedgerDefinition()
	badOpts := laravelmodel.Options[moneyLedgerEntry]{
		Scope:     func(_ context.Context, q *model.Builder[moneyLedgerEntry]) *model.Builder[moneyLedgerEntry] { return q },
		Authorize: func(context.Context, resource.Operation, *moneyLedgerEntry) error { return nil },
		Import: laravelmodel.Import[moneyLedgerEntry]().
			Fields("code", "amount").
			MatchBy("code").
			DecimalMoney("amount").
			AllowCreate(),
	}
	if _, err := laravelmodel.Compile(badDef, badOpts); err == nil || !strings.Contains(err.Error(), "currency") {
		t.Fatalf("expected registration error requiring currency column in Import.Fields, got %v", err)
	}

	app, journal := moneyLedgerApp(t)
	ctx := moneyLedgerContext(app.Context(), journal)

	var beforeSaveOps []resource.Operation
	var afterCommitOps []resource.Operation
	compiled, err := laravelmodel.Compile(moneyLedgerDefinition(), laravelmodel.Options[moneyLedgerEntry]{
		Scope:     func(_ context.Context, q *model.Builder[moneyLedgerEntry]) *model.Builder[moneyLedgerEntry] { return q },
		Authorize: func(context.Context, resource.Operation, *moneyLedgerEntry) error { return nil },
		History:   laravelmodel.History[moneyLedgerEntry]().Fields("code", "currency", "amount", "note"),
		BeforeSave: func(_ context.Context, op resource.Operation, row *moneyLedgerEntry) error {
			beforeSaveOps = append(beforeSaveOps, op)
			if row.Note == "" {
				row.Note = "normalized:" + row.Currency
			}
			return nil
		},
		AfterCommit: func(_ context.Context, op resource.Operation, _ moneyLedgerEntry) error {
			afterCommitOps = append(afterCommitOps, op)
			return nil
		},
		Import: laravelmodel.Import[moneyLedgerEntry]().
			Fields("code", "amount", "currency").
			MatchBy("code").
			DecimalMoney("amount").
			AllowCreate().
			AllowUpdate().
			AllowApply().
			AllowQueue(),
	})
	if err != nil {
		t.Fatal(err)
	}

	imp := asCap[laravelmodel.Importable](t, compiled)
	previewFn, err := imp.PrepareImport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	applyFn, err := imp.PrepareImportApply(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// CSV with amount BEFORE currency (reversed order): RUB (exp 2), JPY (exp 0), KWD (exp 3).
	csvData := "code,amount,currency\nRUB-1,1250.50,RUB\nJPY-1,1250,JPY\nKWD-1,1.250,KWD\n"
	prev, err := previewFn(importing.Request{
		Format: excel.CSV,
		Reader: strings.NewReader(csvData),
		Size:   int64(len(csvData)),
	})
	if err != nil || prev.ErrorCount != 0 || prev.Create != 3 || prev.Confirmation == "" {
		t.Fatalf("unexpected CSV preview: prev=%+v err=%v", prev, err)
	}
	report, err := applyFn(importing.ApplyRequest{
		Request: importing.Request{
			Format: excel.CSV,
			Reader: strings.NewReader(csvData),
			Size:   int64(len(csvData)),
		},
		Confirmation: prev.Confirmation,
	})
	if err != nil || report.Created != 3 {
		t.Fatalf("unexpected CSV apply: report=%+v err=%v", report, err)
	}

	// ReadImportReport replays deterministically after commit.
	replayed, err := imp.ReadImportReport(ctx, importing.ApplyRequest{
		Request: importing.Request{
			Format: excel.CSV,
			Reader: strings.NewReader(csvData),
			Size:   int64(len(csvData)),
		},
		Confirmation: prev.Confirmation,
	})
	if err != nil || replayed.Created != 3 {
		t.Fatalf("unexpected ReadImportReport replay: replayed=%+v err=%v", replayed, err)
	}

	rows, err := model.Query[moneyLedgerEntry]().OrderBy("code").Get(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("load imported rows: len=%d err=%v", len(rows), err)
	}
	wantAmounts := map[string]int64{"JPY-1": 1250, "KWD-1": 1250, "RUB-1": 125050}
	for _, r := range rows {
		if r.Amount != wantAmounts[r.Code] {
			t.Errorf("CSV row %s (%s): amount=%d, want %d", r.Code, r.Currency, r.Amount, wantAmounts[r.Code])
		}
		if r.Note != "normalized:"+r.Currency {
			t.Errorf("BeforeSave did not normalize note on import apply for %s: got %q", r.Code, r.Note)
		}
	}
	if len(beforeSaveOps) == 0 || len(afterCommitOps) != 3 {
		t.Fatalf("expected BeforeSave & 3 AfterCommit hooks on CSV import, got before=%d after=%d",
			len(beforeSaveOps), len(afterCommitOps))
	}

	verifyMoneyXLSXUpdateAndInvalidCurrency(t, ctx, previewFn, applyFn)
}

func verifyMoneyXLSXUpdateAndInvalidCurrency(
	t *testing.T,
	ctx context.Context,
	previewFn func(importing.Request) (importing.Preview, error),
	applyFn func(importing.ApplyRequest) (importing.Report, error),
) {
	t.Helper()
	// CSV with currency BEFORE amount (second column order) updating RUB/JPY/KWD.
	csvCurrencyFirst := "code,currency,amount\nRUB-1,RUB,2000.75\nJPY-1,JPY,1800\nKWD-1,KWD,2.500\n"
	prevCSV2, err := previewFn(importing.Request{
		Format: excel.CSV,
		Reader: strings.NewReader(csvCurrencyFirst),
		Size:   int64(len(csvCurrencyFirst)),
	})
	if err != nil || prevCSV2.ErrorCount != 0 || prevCSV2.Update != 3 || prevCSV2.Confirmation == "" {
		t.Fatalf("unexpected currency-first CSV preview: prev=%+v err=%v", prevCSV2, err)
	}
	repCSV2, err := applyFn(importing.ApplyRequest{
		Request: importing.Request{
			Format: excel.CSV,
			Reader: strings.NewReader(csvCurrencyFirst),
			Size:   int64(len(csvCurrencyFirst)),
		},
		Confirmation: prevCSV2.Confirmation,
	})
	if err != nil || repCSV2.Updated != 3 {
		t.Fatalf("unexpected currency-first CSV apply: report=%+v err=%v", repCSV2, err)
	}
	verifyLedgerAmounts(t, ctx, "CSV currency-first", map[string]int64{
		"RUB-1": 200075, "JPY-1": 1800, "KWD-1": 2500,
	})

	// XLSX with currency BEFORE amount for RUB, JPY, KWD.
	xlsxCurrencyFirst := buildXLSXBuffer(ctx, t, []string{"code", "currency", "amount"}, [][]string{
		{"RUB-1", "RUB", "3100.25"},
		{"JPY-1", "JPY", "2500"},
		{"KWD-1", "KWD", "3.750"},
	})
	prevXLSX, err := previewFn(importing.Request{
		Format: excel.XLSX,
		Reader: bytes.NewReader(xlsxCurrencyFirst),
		Size:   int64(len(xlsxCurrencyFirst)),
	})
	if err != nil || prevXLSX.ErrorCount != 0 || prevXLSX.Update != 3 || prevXLSX.Confirmation == "" {
		t.Fatalf("unexpected currency-first XLSX preview: prev=%+v err=%v", prevXLSX, err)
	}
	reportXLSX, err := applyFn(importing.ApplyRequest{
		Request: importing.Request{
			Format: excel.XLSX,
			Reader: bytes.NewReader(xlsxCurrencyFirst),
			Size:   int64(len(xlsxCurrencyFirst)),
		},
		Confirmation: prevXLSX.Confirmation,
	})
	if err != nil || reportXLSX.Updated != 3 {
		t.Fatalf("unexpected currency-first XLSX apply: report=%+v err=%v", reportXLSX, err)
	}
	verifyLedgerAmounts(t, ctx, "XLSX currency-first", map[string]int64{
		"RUB-1": 310025, "JPY-1": 2500, "KWD-1": 3750,
	})

	// XLSX with amount BEFORE currency (reversed order) for RUB, JPY, KWD.
	xlsxAmountFirst := buildXLSXBuffer(ctx, t, []string{"code", "amount", "currency"}, [][]string{
		{"RUB-1", "4250.90", "RUB"},
		{"JPY-1", "3900", "JPY"},
		{"KWD-1", "5.125", "KWD"},
	})
	prevXLSX2, err := previewFn(importing.Request{
		Format: excel.XLSX,
		Reader: bytes.NewReader(xlsxAmountFirst),
		Size:   int64(len(xlsxAmountFirst)),
	})
	if err != nil || prevXLSX2.ErrorCount != 0 || prevXLSX2.Update != 3 || prevXLSX2.Confirmation == "" {
		t.Fatalf("unexpected amount-first XLSX preview: prev=%+v err=%v", prevXLSX2, err)
	}
	reportXLSX2, err := applyFn(importing.ApplyRequest{
		Request: importing.Request{
			Format: excel.XLSX,
			Reader: bytes.NewReader(xlsxAmountFirst),
			Size:   int64(len(xlsxAmountFirst)),
		},
		Confirmation: prevXLSX2.Confirmation,
	})
	if err != nil || reportXLSX2.Updated != 3 {
		t.Fatalf("unexpected amount-first XLSX apply: report=%+v err=%v", reportXLSX2, err)
	}
	verifyLedgerAmounts(t, ctx, "XLSX amount-first", map[string]int64{
		"RUB-1": 425090, "JPY-1": 3900, "KWD-1": 5125,
	})

	// Invalid currency code must fail cleanly instead of defaulting silently to exponent 2.
	badCSV := "code,amount,currency\nBAD-1,1250,123\n"
	badPrev, err := previewFn(importing.Request{
		Format: excel.CSV,
		Reader: strings.NewReader(badCSV),
		Size:   int64(len(badCSV)),
	})
	if err != nil || badPrev.ErrorCount == 0 {
		t.Fatalf("expected validation error for invalid currency code, got prev=%+v err=%v", badPrev, err)
	}
}

func verifyLedgerAmounts(t *testing.T, ctx context.Context, label string, want map[string]int64) {
	t.Helper()
	for code, wantAmount := range want {
		row, err := model.Query[moneyLedgerEntry]().WhereEq("code", code).First(ctx)
		if err != nil || row.Amount != wantAmount {
			t.Fatalf("%s %s: got amount=%d err=%v, want %d", label, code, row.Amount, err, wantAmount)
		}
	}
}

func TestLifecycleHooksCreateUpdateRollbackBatchAndSoftDeleteMatrix(t *testing.T) {
	app, journal := moneyLedgerApp(t)
	ctx := moneyLedgerContext(app.Context(), journal)

	var beforeOps []resource.Operation
	var afterOps []resource.Operation
	failAfterWrite := false

	def := moneyLedgerDefinition()
	def.BatchEdit = []string{"note"}
	compiled, err := laravelmodel.Compile(def, laravelmodel.Options[moneyLedgerEntry]{
		Scope:     func(_ context.Context, q *model.Builder[moneyLedgerEntry]) *model.Builder[moneyLedgerEntry] { return q },
		Authorize: func(context.Context, resource.Operation, *moneyLedgerEntry) error { return nil },
		History:   laravelmodel.History[moneyLedgerEntry]().Fields("code", "currency", "amount", "note"),
		BeforeSave: func(_ context.Context, op resource.Operation, row *moneyLedgerEntry) error {
			beforeOps = append(beforeOps, op)
			row.Code = strings.ToUpper(strings.TrimSpace(row.Code))
			return nil
		},
		AfterWrite: func(_ context.Context, _ resource.Operation, _ moneyLedgerEntry) error {
			if failAfterWrite {
				return errors.New("forced rollback")
			}
			return nil
		},
		AfterCommit: func(_ context.Context, op resource.Operation, _ moneyLedgerEntry) error {
			afterOps = append(afterOps, op)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create fires BeforeSave + AfterCommit.
	created, err := compiled.Create(ctx, resource.Mutation{Values: map[string]json.RawMessage{
		"code":     json.RawMessage(`"ord-1"`),
		"currency": json.RawMessage(`"USD"`),
		"amount":   json.RawMessage(`1000`),
		"note":     json.RawMessage(`"first"`),
	}})
	id := created.ID
	if err != nil || id == "" {
		t.Fatalf("create failed: id=%q err=%v", id, err)
	}
	if !slices.Equal(beforeOps, []resource.Operation{resource.Create}) ||
		!slices.Equal(afterOps, []resource.Operation{resource.Create}) {
		t.Fatalf("unexpected create hooks: before=%v after=%v", beforeOps, afterOps)
	}

	// 2. Rollback in AfterWrite MUST NOT fire AfterCommit.
	beforeOps, afterOps = nil, nil
	failAfterWrite = true
	_, err = compiled.Update(ctx, id, resource.Mutation{
		Revision: "1",
		Values: map[string]json.RawMessage{
			"code":     json.RawMessage(`"ord-1"`),
			"currency": json.RawMessage(`"USD"`),
			"amount":   json.RawMessage(`1500`),
			"note":     json.RawMessage(`"rolled-back"`),
		},
	})
	if err == nil {
		t.Fatal("expected rollback error from AfterWrite")
	}
	if len(afterOps) != 0 {
		t.Fatalf("AfterCommit must not fire on rolled-back transaction, got %v", afterOps)
	}

	// 3. Normal Update + no-op Update.
	failAfterWrite = false
	beforeOps, afterOps = nil, nil
	if _, err := compiled.Update(ctx, id, resource.Mutation{
		Revision: "1",
		Values: map[string]json.RawMessage{
			"code":     json.RawMessage(`"ORD-1"`),
			"currency": json.RawMessage(`"USD"`),
			"amount":   json.RawMessage(`2000`),
			"note":     json.RawMessage(`"updated"`),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(beforeOps, []resource.Operation{resource.Update}) ||
		!slices.Equal(afterOps, []resource.Operation{resource.Update}) {
		t.Fatalf("unexpected update hooks: before=%v after=%v", beforeOps, afterOps)
	}

	// 4. BatchEdit preview + apply invokes BeforeSave and AfterCommit.
	beforeOps, afterOps = nil, nil
	batcher := asCap[laravelmodel.BatchEditable](t, compiled)
	batchRecords := []resource.BatchEditRecordInput{{
		ID:       id,
		Revision: "2",
		Values:   map[string]json.RawMessage{"note": json.RawMessage(`"batched"`)},
	}}
	bPrev, err := batcher.PreviewBatchEdit(ctx, batchRecords)
	if err != nil || bPrev.Confirmation == "" {
		t.Fatalf("batch preview failed: prev=%+v err=%v", bPrev, err)
	}
	if _, err := batcher.ApplyBatchEdit(ctx, batchRecords, bPrev.Confirmation); err != nil {
		t.Fatalf("batch apply failed: %v", err)
	}
	if !slices.Contains(beforeOps, resource.Update) || !slices.Equal(afterOps, []resource.Operation{resource.Update}) {
		t.Fatalf("unexpected batch hooks: before=%v after=%v", beforeOps, afterOps)
	}

	// 5. Soft-delete trash -> Updating + AfterCommit(Delete),
	// Restore -> Updating + AfterCommit(Restore),
	// ForceDelete -> Deleting + AfterCommit(ForceDelete).
	resetLedgerModelHooks()
	afterOps = nil
	if err := compiled.Delete(ctx, id, "3"); err != nil {
		t.Fatalf("soft-delete trash failed: %v", err)
	}
	if got := resetLedgerModelHooks(); !slices.Equal(got, []string{"updating:ORD-1"}) {
		t.Fatalf("soft-delete trash model hooks = %v, want [updating:ORD-1]", got)
	}
	if !slices.Equal(afterOps, []resource.Operation{resource.Delete}) {
		t.Fatalf("soft-delete trash AfterCommit = %v, want [delete]", afterOps)
	}

	afterOps = nil
	if err := compiled.Restore(ctx, id, "4"); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if got := resetLedgerModelHooks(); !slices.Equal(got, []string{"updating:ORD-1"}) {
		t.Fatalf("restore model hooks = %v, want [updating:ORD-1]", got)
	}
	if !slices.Equal(afterOps, []resource.Operation{resource.Restore}) {
		t.Fatalf("restore AfterCommit = %v, want [restore]", afterOps)
	}

	// Trash again then ForceDelete -> Deleting + AfterCommit(ForceDelete).
	if err := compiled.Delete(ctx, id, "5"); err != nil {
		t.Fatalf("re-trash failed: %v", err)
	}
	resetLedgerModelHooks()
	afterOps = nil
	if err := asCap[laravelmodel.ForceDeletable](t, compiled).ForceDelete(ctx, id, "6"); err != nil {
		t.Fatalf("force-delete failed: %v", err)
	}
	if got := resetLedgerModelHooks(); !slices.Equal(got, []string{"deleting:ORD-1"}) {
		t.Fatalf("force-delete model hooks = %v, want [deleting:ORD-1]", got)
	}
	if !slices.Equal(afterOps, []resource.Operation{resource.ForceDelete}) {
		t.Fatalf("force-delete AfterCommit = %v, want [force_delete]", afterOps)
	}

	verifyOuterTransactionAfterCommit(t, ctx, compiled, &afterOps)
}

func verifyOuterTransactionAfterCommit(
	t *testing.T, ctx context.Context, compiled laravelmodel.Compiled, afterOps *[]resource.Operation,
) {
	t.Helper()
	// 6. Outer transaction rollback after a successful inner write MUST NOT fire AfterCommit prematurely or after rollback.
	*afterOps = nil
	outerRollbackErr := errors.New("outer transaction rollback")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if _, err := compiled.Create(tx, resource.Mutation{Values: map[string]json.RawMessage{
			"code":     json.RawMessage(`"ord-outer-rb"`),
			"currency": json.RawMessage(`"USD"`),
			"amount":   json.RawMessage(`500`),
			"note":     json.RawMessage(`"rolled-back-outer"`),
		}}); err != nil {
			return err
		}
		if len(*afterOps) != 0 {
			return fmt.Errorf("AfterCommit fired prematurely before outer commit: %v", *afterOps)
		}
		return outerRollbackErr
	})
	if !errors.Is(err, outerRollbackErr) {
		t.Fatalf("expected outer rollback error, got %v", err)
	}
	if len(*afterOps) != 0 {
		t.Fatalf("AfterCommit must not fire when outer transaction rolls back, got %v", *afterOps)
	}
	if count, err := model.Query[moneyLedgerEntry]().WhereEq("code", "ORD-OUTER-RB").Count(ctx); err != nil || count != 0 {
		t.Fatalf("rolled-back outer write persisted: count=%d err=%v", count, err)
	}

	// 7. Outer transaction commit fires AfterCommit strictly after the outer transaction finishes.
	*afterOps = nil
	if err := db.Transaction(ctx, func(tx context.Context) error {
		if _, err := compiled.Create(tx, resource.Mutation{Values: map[string]json.RawMessage{
			"code":     json.RawMessage(`"ord-outer-ok"`),
			"currency": json.RawMessage(`"USD"`),
			"amount":   json.RawMessage(`750`),
			"note":     json.RawMessage(`"committed-outer"`),
		}}); err != nil {
			return err
		}
		if len(*afterOps) != 0 {
			return fmt.Errorf("AfterCommit fired prematurely before outer commit: %v", *afterOps)
		}
		return nil
	}); err != nil {
		t.Fatalf("outer commit transaction failed: %v", err)
	}
	if !slices.Equal(*afterOps, []resource.Operation{resource.Create}) {
		t.Fatalf("AfterCommit after outer commit = %v, want [create]", *afterOps)
	}
}
