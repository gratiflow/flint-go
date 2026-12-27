package adminauth_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panelstore"
)

func TestNewPasswordHasherValidation(t *testing.T) {
	t.Parallel()

	for _, bad := range []adminauth.PasswordHasherConfig{
		{Algorithm: "md5"},
		{BcryptRounds: 2},
		{Argon2MemoryKB: 32},
		{Argon2Time: 99},
		{Argon2Threads: 99},
		{Argon2KeyLen: 8},
		{Algorithm: adminauth.HashBcrypt, MaxBytes: 128},
		{Algorithm: adminauth.HashArgon2id, MaxBytes: 4},
		{Algorithm: adminauth.HashArgon2id, MaxBytes: 4096},
	} {
		if _, err := adminauth.NewPasswordHasher(bad); err == nil {
			t.Fatalf("expected error for invalid config %+v", bad)
		}
	}
}

func TestPasswordHasherMultiAlgorithmAndEnv(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	argonHasher, err := adminauth.NewPasswordHasher(adminauth.PasswordHasherConfig{
		Algorithm:      adminauth.HashArgon2id,
		BcryptRounds:   4,
		Argon2MemoryKB: 8 * 1024,
		Argon2Time:     1,
		Argon2Threads:  1,
		Argon2KeyLen:   32,
	})
	if err != nil {
		t.Fatal(err)
	}
	bcryptHasher, err := adminauth.NewPasswordHasher(adminauth.PasswordHasherConfig{
		Algorithm:      adminauth.HashBcrypt,
		BcryptRounds:   4,
		Argon2MemoryKB: 8 * 1024,
		Argon2Time:     1,
		Argon2Threads:  1,
	})
	if err != nil {
		t.Fatal(err)
	}

	const pw = "StrongAdminPassword!2026"
	argonDigest, err := argonHasher.Make(ctx, pw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(argonDigest, "$argon2id$v=19$m=8192,t=1,p=1$") {
		t.Fatalf("unexpected argon2id digest: %q", argonDigest)
	}
	bcryptDigest, err := bcryptHasher.Make(ctx, pw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(bcryptDigest, "$2y$") {
		t.Fatalf("unexpected bcrypt digest: %q", bcryptDigest)
	}

	// Cross-algorithm verification and NeedsRehash detection.
	if !argonHasher.CheckLogin(ctx, pw, argonDigest) || argonHasher.CheckLogin(ctx, "wrong-pass", argonDigest) {
		t.Fatal("argon2id self-verification failed")
	}
	if !argonHasher.CheckLogin(ctx, pw, bcryptDigest) || !argonHasher.NeedsRehash(ctx, bcryptDigest) {
		t.Fatal("argon2id hasher should verify bcrypt and request rehash")
	}
	if argonHasher.NeedsRehash(ctx, argonDigest) {
		t.Fatal("matching argon2id digest should not need rehash")
	}
	if !bcryptHasher.CheckLogin(ctx, pw, argonDigest) || !bcryptHasher.NeedsRehash(ctx, argonDigest) {
		t.Fatal("bcrypt hasher should verify argon2id and request rehash")
	}
	if bcryptHasher.NeedsRehash(ctx, bcryptDigest) {
		t.Fatal("matching bcrypt digest should not need rehash")
	}
	if argonHasher.CheckLogin(ctx, pw, "") || bcryptHasher.CheckLogin(ctx, pw, "malformed") {
		t.Fatal("empty or malformed hashes must fail CheckLogin")
	}

	// Env lookup.
	envValues := map[string]string{
		"FLINT_PASSWORD_HASH":      "argon2id",
		"FLINT_ARGON2_MEMORY":      "8192",
		"FLINT_ARGON2_TIME":        "2",
		"FLINT_ARGON2_THREADS":     "1",
		"FLINT_PASSWORD_MAX_BYTES": "160",
	}
	envHasher, err := adminauth.PasswordHasherFromLookup(func(k string) string { return envValues[k] })
	if err != nil {
		t.Fatal(err)
	}
	if envHasher.MaxPasswordBytes() != 160 {
		t.Fatalf("MaxPasswordBytes = %d, want 160", envHasher.MaxPasswordBytes())
	}
	if !envHasher.NeedsRehash(ctx, argonDigest) {
		t.Fatal("different Argon2id time parameter must require rehash")
	}
	if _, err := adminauth.PasswordHasherFromLookup(func(string) string { return "not-a-number" }); err == nil {
		t.Fatal("expected error for invalid env values")
	}
}

func TestAuthenticateTransparentRehashBcryptAndArgon2id(t *testing.T) {
	t.Parallel()

	const prefix = "rehash_"
	migrations := adminauth.Migrations()
	for i, m := range migrations {
		migrations[i].Run = func(ctx context.Context) error {
			return m.Run(panelstore.WithPrefix(ctx, prefix))
		}
	}
	client := laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations,
	}, laraveltest.Env(map[string]string{
		"DATABASE_URL":  "sqlite:" + filepath.Join(t.TempDir(), "rehash.sqlite"),
		"BCRYPT_ROUNDS": "4",
	}))
	client.Command("migrate --force").AssertSuccessful()

	baseCtx := panelstore.WithPrefix(client.Context(), prefix)
	table := db.Table(panelstore.Table(baseCtx, panelstore.AdminAccounts)).On(db.From(baseCtx).Writer())

	const (
		email      = "migrate@example.test"
		shortPass  = "MigratePassword!2026"
		longEmail  = "long@example.test"
		longPass80 = "LongArgon2idPassword-0123456789-0123456789-0123456789-0123456789-0123456789-extra"
	)

	// Start with a native bcrypt hash.
	initialBcrypt, err := hash.Hasher{Rounds: 4}.Make(shortPass)
	if err != nil {
		t.Fatal(err)
	}
	if err := table.Insert(baseCtx, db.Values{
		"email": email, "password_hash": initialBcrypt, "display_name": "Migrated",
	}); err != nil {
		t.Fatal(err)
	}

	argonHasher, err := adminauth.NewPasswordHasher(adminauth.PasswordHasherConfig{
		Algorithm:      adminauth.HashArgon2id,
		BcryptRounds:   4,
		Argon2MemoryKB: 8 * 1024,
		Argon2Time:     1,
		Argon2Threads:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	argonCtx := adminauth.WithPasswordHasher(baseCtx, argonHasher)

	// Login under Argon2id target verifies bcrypt and transparently upgrades to PHC Argon2id without bumping SecurityVersion.
	acc, ok, err := adminauth.Authenticate(argonCtx, email, shortPass)
	if err != nil || !ok || acc.SecurityVersion != 0 {
		t.Fatalf("argon login upgrade failed: acc=%+v ok=%v err=%v", acc, ok, err)
	}
	stored, err := table.WhereEq("email", email).Select("password_hash").First[string](baseCtx)
	if err != nil || !strings.HasPrefix(stored, "$argon2id$v=19$") {
		t.Fatalf("expected transparent upgrade to argon2id, got %q (err=%v)", stored, err)
	}

	// Switch target back to bcrypt: existing Argon2id hash verifies and upgrades back to $2y$.
	bcryptHasher, err := adminauth.NewPasswordHasher(adminauth.PasswordHasherConfig{
		Algorithm:      adminauth.HashBcrypt,
		BcryptRounds:   4,
		Argon2MemoryKB: 8 * 1024,
		Argon2Time:     1,
		Argon2Threads:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	bcryptCtx := adminauth.WithPasswordHasher(baseCtx, bcryptHasher)
	acc2, ok, err := adminauth.Authenticate(bcryptCtx, email, shortPass)
	if err != nil || !ok || acc2.SecurityVersion != acc.SecurityVersion {
		t.Fatalf("bcrypt login upgrade failed: acc=%+v ok=%v err=%v", acc2, ok, err)
	}
	stored2, err := table.WhereEq("email", email).Select("password_hash").First[string](baseCtx)
	if err != nil || !strings.HasPrefix(stored2, "$2y$") {
		t.Fatalf("expected transparent upgrade back to bcrypt, got %q (err=%v)", stored2, err)
	}

	// Edge case: >72-byte password hashed with Argon2id still logs in when target is bcrypt without truncating or failing.
	_, longDigest, err := adminauth.PrepareAdminCredentials(argonCtx, longEmail, longPass80)
	if err != nil {
		t.Fatal(err)
	}
	if err := table.Insert(baseCtx, db.Values{
		"email": longEmail, "password_hash": longDigest, "display_name": "LongPass",
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := adminauth.Authenticate(bcryptCtx, longEmail, longPass80); err != nil || !ok {
		t.Fatalf("expected >72-byte argon2id password to authenticate under bcrypt target: ok=%v err=%v", ok, err)
	}
	storedLong, err := table.WhereEq("email", longEmail).Select("password_hash").First[string](baseCtx)
	if err != nil || storedLong != longDigest {
		t.Fatalf("expected >72-byte argon2id hash to stay intact instead of truncating, got %q (err=%v)", storedLong, err)
	}
}
