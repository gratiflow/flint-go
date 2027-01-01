package adminauth //nolint:testpackage // Check proof deadlines and the committed outbox in one transaction.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/session"
	"go.laravel.com/web"
)

func TestRecoveryLoginScope(t *testing.T) {
	t.Parallel()
	owner := Account{ID: 1, SecurityVersion: 2}
	proof := recoveryLogin{AccountID: 1, Version: 2, At: 100}
	for _, tc := range []struct {
		id, version, second int64
		want                bool
	}{
		{1, 2, 99, false}, {1, 2, 100, true}, {1, 2, 399, true}, {1, 2, 400, false}, {2, 2, 110, false}, {1, 3, 110, false},
	} {
		a := owner
		a.ID, a.SecurityVersion = tc.id, tc.version
		if proof.valid(a, time.Unix(tc.second, 0)) != tc.want {
			t.Errorf("unexpected grant for %+v", tc)
		}
	}
}

func TestRecoveryLoginBoundToRotatedSession(t *testing.T) {
	t.Parallel()
	a := Account{ID: 1, SecurityVersion: 2}
	ctx := laraveltest.New(t, laravel.Options{}).Context()
	key, err := crypt.From(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin", nil)).WithContext(ctx)
	r.SetSession(session.New("", nil))
	r = bindCSRFRecovery(r, key, r.Session().ID())
	r.Session().Put(session.UserIDKey, "1")
	RememberRecoveryLogin(r, a)
	if _, ok := FactorManagement(r, a); !ok {
		t.Fatal("lost proof on original session")
	}
	r.Session().Regenerate()
	if _, ok := FactorManagement(r, a); ok || !r.Session().Exists(recoveryLoginKey) {
		t.Fatal("the retained proof must not authorize the newly rotated session")
	}
}

func TestFactorRegenerationTransaction(t *testing.T) {
	t.Parallel()
	mail := &securityTestMailer{}
	settings := Settings{MFA: Required, Mail: mail}
	_, ctx, a := setupSecurityDB(t, settings, "sqlite::memory:", sqlite.Driver)
	if got, err := RegenerateCodes(ctx, settings, a, securityTestPassword, ""); !errors.Is(err, ErrUnavailable) || got != nil {
		t.Fatal("generated codes without enrollment")
	}
	secret := NewTOTP()
	codes, err := configureFactor(ctx, a, FactorTOTP, secret, -1)
	if err != nil {
		t.Fatal(err)
	}
	original, err := ReadFactor(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkRegenerationRejections(t, ctx, settings, a, codes, mail)
	fresh, err := RegenerateCodes(ctx, settings, a, securityTestPassword, codes[0])
	if err != nil || len(fresh) != 8 || len(mail.delivered) != 0 {
		t.Fatalf("regeneration: %v", err)
	}
	if got, err := RegenerateCodes(ctx, settings, a, securityTestPassword, fresh[0]); !IsDenied(err) || got != nil {
		t.Fatal("accepted a stale session")
	}
	if current, err := ReadFactor(ctx, a.ID); err != nil || current != original {
		t.Fatal("regeneration replaced the factor")
	}
	current, err := Find(ctx, a.ID)
	if err != nil || current.SecurityVersion != a.SecurityVersion+1 {
		t.Fatal("session version was not advanced once")
	}
	processSecurityDelivery(t, ctx, mail)
	if len(mail.delivered) != 1 {
		t.Fatal("expected one notice")
	}
	notice := mail.delivered[0]
	if notice.Secret || notice.Event != "recovery_codes_regenerated" || notice.To != securityTestEmail ||
		!strings.Contains(notice.Text, "New recovery codes were generated.") {
		t.Fatal("unsafe or misdirected delivery")
	}
	for _, value := range slices.Concat(codes, fresh, []string{secret, securityTestPassword}) {
		if strings.Contains(notice.Subject+notice.HTML+notice.Text, value) {
			t.Fatal("notification includes authentication material")
		}
	}
	if more, err := deliverNext(ctx, mail, ""); err != nil || more {
		t.Fatal("notification delivered twice")
	}
	proof, err := BeginFactor(ctx, current)
	if err != nil {
		t.Fatal(err)
	}
	if err := CompleteLogin(ctx, current, settings, proof, codes[1]); !IsDenied(err) {
		t.Fatal("old code still works")
	}
	if err := CompleteLogin(ctx, current, settings, proof, fresh[0]); err != nil {
		t.Fatal(err)
	}
	if count, err := RemainingCodes(ctx, a.ID); err != nil || count != 7 {
		t.Fatal("new code was not consumed")
	}
}

func TestFactorChangeCannotCompleteAfterCancellationOrExpiry(t *testing.T) {
	t.Parallel()
	settings := Settings{MFA: Required}
	app, ctx, a := setupSecurityDB(t, settings, "sqlite::memory:", sqlite.Driver)
	now := time.Now().Truncate(time.Second)
	app.TravelTo(now)
	seed := NewTOTP()
	codes, err := configureFactor(ctx, a, FactorTOTP, seed, -1)
	if err != nil {
		t.Fatal(err)
	}
	original, err := ReadFactor(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, reason := range []string{"cancel", "expire", "attempts"} {
		id, err := BeginMFAChange(ctx, settings, a, securityTestPassword, codes[i])
		if err != nil {
			t.Fatal(err)
		}
		replacement := NewTOTP()
		switch reason {
		case "cancel":
			if err := CancelFactor(ctx, a, id); err != nil {
				t.Fatal(err)
			}
		case "expire":
			now = now.Add(PendingLifetime)
			app.TravelTo(now)
		case "attempts":
			exhaustFactorAttempts(t, ctx, settings, a, id, replacement)
		}
		got, err := CompleteFactor(ctx, settings, a, id, FactorTOTP, replacement, testSecurityOTP(t, replacement, now), "")
		if !IsDenied(err) || got != nil {
			t.Fatalf("accepted replacement after %s", reason)
		}
		if current, err := ReadFactor(ctx, a.ID); err != nil || current != original {
			t.Fatalf("retired factor on %s", reason)
		}
		if remaining, err := RemainingCodes(ctx, a.ID); err != nil || remaining != len(codes)-i-1 {
			t.Fatalf("changed other codes on %s", reason)
		}
	}
	proof, err := BeginFactor(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if err := CompleteLogin(ctx, a, settings, proof, testSecurityOTP(t, seed, now)); err != nil {
		t.Fatalf("original factor lost: %v", err)
	}
}

func exhaustFactorAttempts(t *testing.T, ctx context.Context, settings Settings, a Account, id, replacement string) {
	t.Helper()
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		got, err := CompleteFactor(ctx, settings, a, id, FactorTOTP, replacement, "wrong", "")
		want := ErrInvalid
		if attempt == MaxAttempts {
			want = ErrExpired
		}
		if !errors.Is(err, want) || got != nil {
			t.Fatalf("attempt %d: want %v without codes, got %v", attempt, want, err)
		}
	}
}

func checkRegenerationRejections(
	t *testing.T, ctx context.Context, settings Settings, a Account, codes []string, mail *securityTestMailer,
) {
	t.Helper()
	assertUnchanged := func() {
		t.Helper()
		if account, err := Find(ctx, a.ID); err != nil || account != a {
			t.Fatal("changed the account")
		}
		if remaining, err := RemainingCodes(ctx, a.ID); err != nil || remaining != len(codes) {
			t.Fatal("spent a code on failure")
		}
		if count, err := securityTableQuery(ctx, AdminOutbox).Count(ctx); err != nil || count != 0 {
			t.Fatal("unexpected notification")
		}
		if len(mail.delivered) != 0 {
			t.Fatal("mail sent outside the worker")
		}
	}
	for _, test := range []struct {
		s              Settings
		password, code string
	}{
		{Settings{MFA: Off}, securityTestPassword, codes[0]},
		{settings, "wrong", codes[0]},
		{settings, securityTestPassword, "wrong"},
		{settings, securityTestPassword, ""},
	} {
		if got, err := RegenerateCodes(ctx, test.s, a, test.password, test.code); !IsDenied(err) || got != nil {
			t.Fatal("unverified regeneration")
		}
		assertUnchanged()
	}
	rollback := errors.New("rollback")
	err := db.Transaction(ctx, func(tx context.Context) error {
		if _, err := RegenerateCodes(tx, settings, a, securityTestPassword, codes[0]); err != nil {
			return err
		}
		if count, err := securityTableQuery(tx, AdminOutbox).Count(tx); err != nil || count != 1 || len(mail.delivered) != 0 {
			t.Fatal("outbox must stage one delivery")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	assertUnchanged()
}
