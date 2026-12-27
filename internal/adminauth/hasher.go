package adminauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"go.laravel.com/hash"
	"golang.org/x/crypto/argon2"
)

// HashAlgorithm selects the target password hashing algorithm used for new hashes
// and transparent rehash upgrades on login.
type HashAlgorithm string

const (
	// HashBcrypt produces standard $2y$ bcrypt hashes.
	HashBcrypt HashAlgorithm = "bcrypt"
	// HashArgon2id produces standard PHC $argon2id$v=19$... hashes.
	HashArgon2id HashAlgorithm = "argon2id"

	defaultArgon2MemoryKB uint32 = 64 * 1024
	defaultArgon2Time     uint32 = 3
	defaultArgon2Threads  uint8  = 4
	defaultArgon2KeyLen   uint32 = 32
	argon2SaltLen                = 16

	minArgon2MemoryKB       uint32 = 1024
	minVerifyArgon2MemoryKB uint32 = 64
	maxArgon2MemoryKB       uint32 = 512 * 1024
	maxArgon2Time           uint32 = 16
	maxArgon2Threads        uint8  = 32
	minArgon2KeyLen         uint32 = 16
	maxArgon2KeyLen         uint32 = 64
	minArgon2SaltLen               = 8
	maxArgon2SaltLen               = 64

	defaultArgon2MaxBytes = 256
	maxAuthPasswordBytes  = 1024
)

var dummyArgon2Salt = []byte("flint-dummy-salt")

// PasswordHasher hashes, verifies, and checks upgrade eligibility for independent
// administrator passwords. When omitted from adminauth.Config, Flint delegates
// directly to go.laravel.com/hash.
type PasswordHasher interface {
	Make(ctx context.Context, password string) (string, error)
	CheckLogin(ctx context.Context, password, hashed string) bool
	NeedsRehash(ctx context.Context, hashed string) bool
	MaxPasswordBytes() int
}

// PasswordHasherConfig configures Flint's built-in multi-algorithm password hasher
// supporting bcrypt ($2a$/$2b$/$2y$) and PHC Argon2id ($argon2id$v=19$...).
type PasswordHasherConfig struct {
	// Algorithm selects the target algorithm for Make and NeedsRehash.
	// Empty defaults to HashBcrypt. Both bcrypt and Argon2id hashes are always verified.
	Algorithm HashAlgorithm
	// BcryptRounds overrides Laravel's configured BCRYPT_ROUNDS when non-zero.
	BcryptRounds int
	// Argon2MemoryKB sets Argon2id memory usage in KiB. Zero defaults to 65536 (64 MiB).
	Argon2MemoryKB uint32
	// Argon2Time sets the Argon2id iteration count. Zero defaults to 3.
	Argon2Time uint32
	// Argon2Threads sets Argon2id parallelism. Zero defaults to 4.
	Argon2Threads uint8
	// Argon2KeyLen sets the derived Argon2id key length in bytes. Zero defaults to 32.
	Argon2KeyLen uint32
	// MaxBytes caps accepted plaintext password bytes for Make and password validation.
	// Zero defaults to 72 for bcrypt and 256 for Argon2id.
	MaxBytes int
}

type passwordHasherKey struct{}

// WithPasswordHasher binds an optional PasswordHasher into ctx for independent admin auth flows.
func WithPasswordHasher(ctx context.Context, hasher PasswordHasher) context.Context {
	if hasher == nil {
		return ctx
	}
	return context.WithValue(ctx, passwordHasherKey{}, hasher)
}

// PasswordHasherFrom returns the bound PasswordHasher or a native go.laravel.com/hash adapter.
func PasswordHasherFrom(ctx context.Context) PasswordHasher {
	if ctx != nil {
		if hasher, ok := ctx.Value(passwordHasherKey{}).(PasswordHasher); ok && hasher != nil {
			return hasher
		}
	}
	return laravelPasswordHasher{}
}

func hasCustomPasswordHasher(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	hasher, ok := ctx.Value(passwordHasherKey{}).(PasswordHasher)
	return ok && hasher != nil
}

type laravelPasswordHasher struct{}

func (laravelPasswordHasher) Make(ctx context.Context, password string) (string, error) {
	return hash.Make(ctx, password)
}

func (laravelPasswordHasher) CheckLogin(ctx context.Context, password, hashed string) bool {
	return hash.From(ctx).CheckLogin(password, hashed)
}

func (laravelPasswordHasher) NeedsRehash(ctx context.Context, hashed string) bool {
	return hash.NeedsRehash(ctx, hashed)
}

func (laravelPasswordHasher) MaxPasswordBytes() int {
	return hash.MaxBytes
}

type multiPasswordHasher struct {
	cfg PasswordHasherConfig
}

// NewPasswordHasher validates cfg and constructs a multi-algorithm PasswordHasher
// that verifies both bcrypt and PHC Argon2id hashes and upgrades hashes on login.
func NewPasswordHasher(cfg PasswordHasherConfig) (PasswordHasher, error) {
	if cfg.Algorithm == "" {
		cfg.Algorithm = HashBcrypt
	}
	switch cfg.Algorithm {
	case HashBcrypt, HashArgon2id:
	default:
		return nil, fmt.Errorf("flint adminauth: unsupported password hash algorithm %q", cfg.Algorithm)
	}
	if cfg.BcryptRounds != 0 && (cfg.BcryptRounds < hash.MinRounds || cfg.BcryptRounds > hash.MaxRounds) {
		return nil, fmt.Errorf("flint adminauth: bcrypt rounds %d out of range [%d, %d]",
			cfg.BcryptRounds, hash.MinRounds, hash.MaxRounds)
	}
	if cfg.Argon2MemoryKB == 0 {
		cfg.Argon2MemoryKB = defaultArgon2MemoryKB
	}
	if cfg.Argon2MemoryKB < minArgon2MemoryKB || cfg.Argon2MemoryKB > maxArgon2MemoryKB {
		return nil, fmt.Errorf("flint adminauth: argon2id memory %d KiB out of range [%d, %d]",
			cfg.Argon2MemoryKB, minArgon2MemoryKB, maxArgon2MemoryKB)
	}
	if cfg.Argon2Time == 0 {
		cfg.Argon2Time = defaultArgon2Time
	}
	if cfg.Argon2Time > maxArgon2Time {
		return nil, fmt.Errorf("flint adminauth: argon2id time %d out of range [1, %d]", cfg.Argon2Time, maxArgon2Time)
	}
	if cfg.Argon2Threads == 0 {
		cfg.Argon2Threads = defaultArgon2Threads
	}
	if cfg.Argon2Threads > maxArgon2Threads {
		return nil, fmt.Errorf("flint adminauth: argon2id threads %d out of range [1, %d]", cfg.Argon2Threads, maxArgon2Threads)
	}
	if cfg.Argon2KeyLen == 0 {
		cfg.Argon2KeyLen = defaultArgon2KeyLen
	}
	if cfg.Argon2KeyLen < minArgon2KeyLen || cfg.Argon2KeyLen > maxArgon2KeyLen {
		return nil, fmt.Errorf("flint adminauth: argon2id key length %d out of range [%d, %d]",
			cfg.Argon2KeyLen, minArgon2KeyLen, maxArgon2KeyLen)
	}
	if cfg.MaxBytes == 0 {
		if cfg.Algorithm == HashArgon2id {
			cfg.MaxBytes = defaultArgon2MaxBytes
		} else {
			cfg.MaxBytes = hash.MaxBytes
		}
	}
	if cfg.Algorithm == HashBcrypt && cfg.MaxBytes > hash.MaxBytes {
		return nil, fmt.Errorf("flint adminauth: bcrypt max password bytes %d exceeds %d", cfg.MaxBytes, hash.MaxBytes)
	}
	if cfg.MaxBytes < minPasswordRunes || cfg.MaxBytes > maxAuthPasswordBytes {
		return nil, fmt.Errorf("flint adminauth: max password bytes %d out of range [%d, %d]",
			cfg.MaxBytes, minPasswordRunes, maxAuthPasswordBytes)
	}
	return &multiPasswordHasher{cfg: cfg}, nil
}

// PasswordHasherFromEnv constructs a multi-algorithm PasswordHasher from process
// environment variables (FLINT_PASSWORD_HASH, FLINT_BCRYPT_ROUNDS,
// FLINT_ARGON2_MEMORY, FLINT_ARGON2_TIME, FLINT_ARGON2_THREADS,
// FLINT_ARGON2_KEY_LEN, FLINT_PASSWORD_MAX_BYTES).
func PasswordHasherFromEnv() (PasswordHasher, error) {
	return PasswordHasherFromLookup(os.Getenv)
}

// PasswordHasherFromLookup constructs a multi-algorithm PasswordHasher using getenv.
func PasswordHasherFromLookup(getenv func(string) string) (PasswordHasher, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	var cfg PasswordHasherConfig
	if raw := strings.ToLower(strings.TrimSpace(getenv("FLINT_PASSWORD_HASH"))); raw != "" {
		cfg.Algorithm = HashAlgorithm(raw)
	}
	if err := parseEnvInt(getenv, "FLINT_BCRYPT_ROUNDS", &cfg.BcryptRounds); err != nil {
		return nil, err
	}
	if err := parseEnvUint32(getenv, "FLINT_ARGON2_MEMORY", &cfg.Argon2MemoryKB); err != nil {
		return nil, err
	}
	if err := parseEnvUint32(getenv, "FLINT_ARGON2_TIME", &cfg.Argon2Time); err != nil {
		return nil, err
	}
	if err := parseEnvUint8(getenv, "FLINT_ARGON2_THREADS", &cfg.Argon2Threads); err != nil {
		return nil, err
	}
	if err := parseEnvUint32(getenv, "FLINT_ARGON2_KEY_LEN", &cfg.Argon2KeyLen); err != nil {
		return nil, err
	}
	if err := parseEnvInt(getenv, "FLINT_PASSWORD_MAX_BYTES", &cfg.MaxBytes); err != nil {
		return nil, err
	}
	return NewPasswordHasher(cfg)
}

func parseEnvInt(getenv func(string) string, key string, dst *int) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("flint adminauth: invalid %s: %w", key, err)
	}
	*dst = v
	return nil
}

func parseEnvUint32(getenv func(string) string, key string, dst *uint32) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return fmt.Errorf("flint adminauth: invalid %s: %w", key, err)
	}
	*dst = uint32(v)
	return nil
}

func parseEnvUint8(getenv func(string) string, key string, dst *uint8) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseUint(raw, 10, 8)
	if err != nil {
		return fmt.Errorf("flint adminauth: invalid %s: %w", key, err)
	}
	*dst = uint8(v)
	return nil
}

func (m *multiPasswordHasher) MaxPasswordBytes() int {
	return m.cfg.MaxBytes
}

func (m *multiPasswordHasher) Make(ctx context.Context, password string) (string, error) {
	if len(password) > m.cfg.MaxBytes {
		return "", hash.ErrTooLong
	}
	if m.cfg.Algorithm == HashArgon2id {
		return m.makeArgon2id(password)
	}
	return m.bcryptHasher(ctx).Make(password)
}

func (m *multiPasswordHasher) makeArgon2id(password string) (string, error) {
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("flint adminauth: generate password salt: %w", err)
	}
	derived := argon2.IDKey(
		[]byte(password), salt, m.cfg.Argon2Time, m.cfg.Argon2MemoryKB, m.cfg.Argon2Threads, m.cfg.Argon2KeyLen,
	)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		m.cfg.Argon2MemoryKB,
		m.cfg.Argon2Time,
		m.cfg.Argon2Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(derived),
	), nil
}

func (m *multiPasswordHasher) CheckLogin(ctx context.Context, password, hashed string) bool {
	if password == "" || len(password) > maxAuthPasswordBytes {
		return false
	}
	if strings.HasPrefix(hashed, "$argon2id$") {
		parsed, ok := parseArgon2idPHC(hashed)
		if !ok {
			m.dummyWork(ctx, password)
			return false
		}
		derived := argon2.IDKey([]byte(password), parsed.salt, parsed.time, parsed.memoryKB, parsed.threads, parsed.keyLen)
		return subtle.ConstantTimeCompare(derived, parsed.digest) == 1
	}
	if isBcryptHash(hashed) {
		if len(password) > hash.MaxBytes {
			m.dummyWork(ctx, password)
			return false
		}
		return hash.Check(password, hashed)
	}
	m.dummyWork(ctx, password)
	return false
}

func (m *multiPasswordHasher) NeedsRehash(ctx context.Context, hashed string) bool {
	if m.cfg.Algorithm == HashArgon2id {
		parsed, ok := parseArgon2idPHC(hashed)
		if !ok {
			return true
		}
		return parsed.memoryKB != m.cfg.Argon2MemoryKB ||
			parsed.time != m.cfg.Argon2Time ||
			parsed.threads != m.cfg.Argon2Threads ||
			parsed.keyLen != m.cfg.Argon2KeyLen
	}
	return m.bcryptHasher(ctx).NeedsRehash(hashed)
}

func (m *multiPasswordHasher) dummyWork(ctx context.Context, password string) {
	if m.cfg.Algorithm == HashArgon2id {
		pw := password[:min(len(password), m.cfg.MaxBytes)]
		_ = argon2.IDKey([]byte(pw), dummyArgon2Salt, m.cfg.Argon2Time, m.cfg.Argon2MemoryKB, m.cfg.Argon2Threads, m.cfg.Argon2KeyLen)
		return
	}
	_ = m.bcryptHasher(ctx).CheckLogin(password[:min(len(password), hash.MaxBytes)], "")
}

func (m *multiPasswordHasher) bcryptHasher(ctx context.Context) hash.Hasher {
	if m.cfg.BcryptRounds > 0 {
		return hash.Hasher{Rounds: m.cfg.BcryptRounds}
	}
	if h, ok := laravelHasherFromContext(ctx); ok {
		return h
	}
	return hash.Hasher{}
}

func laravelHasherFromContext(ctx context.Context) (result hash.Hasher, ok bool) {
	if ctx == nil {
		return hash.Hasher{}, false
	}
	defer func() {
		if recover() != nil {
			result, ok = hash.Hasher{}, false
		}
	}()
	return hash.From(ctx), true
}

func isBcryptHash(hashed string) bool {
	return len(hashed) == 60 &&
		(strings.HasPrefix(hashed, "$2y$") || strings.HasPrefix(hashed, "$2b$") || strings.HasPrefix(hashed, "$2a$"))
}

type parsedArgon2id struct {
	memoryKB uint32
	time     uint32
	threads  uint8
	keyLen   uint32
	salt     []byte
	digest   []byte
}

func parseArgon2idPHC(hashed string) (parsedArgon2id, bool) {
	parts := strings.Split(hashed, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return parsedArgon2id{}, false
	}
	if parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return parsedArgon2id{}, false
	}
	params := strings.Split(parts[3], ",")
	if len(params) != 3 {
		return parsedArgon2id{}, false
	}
	mem, ok := parseArgon2Uint32Param(params[0], "m=")
	if !ok || mem < minVerifyArgon2MemoryKB || mem > maxArgon2MemoryKB {
		return parsedArgon2id{}, false
	}
	iterations, ok := parseArgon2Uint32Param(params[1], "t=")
	if !ok || iterations < 1 || iterations > maxArgon2Time {
		return parsedArgon2id{}, false
	}
	parallelism, ok := parseArgon2Uint32Param(params[2], "p=")
	if !ok || parallelism < 1 || parallelism > uint32(maxArgon2Threads) {
		return parsedArgon2id{}, false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < minArgon2SaltLen || len(salt) > maxArgon2SaltLen {
		return parsedArgon2id{}, false
	}
	digest, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(digest) < int(minArgon2KeyLen) || len(digest) > int(maxArgon2KeyLen) {
		return parsedArgon2id{}, false
	}
	keyLen, err := strconv.ParseUint(strconv.Itoa(len(digest)), 10, 32)
	if err != nil {
		return parsedArgon2id{}, false
	}
	return parsedArgon2id{
		memoryKB: mem,
		time:     iterations,
		threads:  uint8(parallelism),
		keyLen:   uint32(keyLen),
		salt:     salt,
		digest:   digest,
	}, true
}

func parseArgon2Uint32Param(token, prefix string) (uint32, bool) {
	raw, ok := strings.CutPrefix(token, prefix)
	if !ok || raw == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}

// ValidatePasswordHasher returns an error when a custom hasher reports an invalid byte limit.
func ValidatePasswordHasher(hasher PasswordHasher) error {
	if hasher == nil {
		return nil
	}
	if maxBytes := hasher.MaxPasswordBytes(); maxBytes < minPasswordRunes || maxBytes > maxAuthPasswordBytes {
		return errors.New("flint adminauth: invalid password hasher max byte limit")
	}
	return nil
}
