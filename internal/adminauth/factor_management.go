package adminauth

import (
	"context"
	"errors"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/web"
)

const recoveryLoginKey = "flint.admin.recovery_login"

// A successful password + recovery-code login can be the owner's last
// remaining proof. Retain only the result in that rotated server session.
type recoveryLogin struct {
	AccountID, Version, At int64
	Binding                string
}

type recoveryLoginContext struct{}

func RememberRecoveryLogin(r *web.Request, a Account) {
	if binding := DocumentSessionBinding(r); binding != "" {
		r.Session().Put(recoveryLoginKey, recoveryLogin{a.ID, a.SecurityVersion, date.Now(r).Unix(), binding})
	}
}

func (proof recoveryLogin) valid(a Account, now time.Time) bool {
	return proof.AccountID == a.ID && proof.Version == a.SecurityVersion && proof.At > 0 &&
		now.Unix() >= proof.At && now.Unix()-proof.At < int64(PendingLifetime/time.Second)
}

// FactorManagement scopes the proof to replacement and regeneration. Other
// protected actions still require their own factor, including disablement.
func FactorManagement(r *web.Request, a Account) (context.Context, bool) {
	proof, ok := r.Session().Value[recoveryLogin](recoveryLoginKey)
	if !ok || !proof.valid(a, date.Now(r)) || proof.Binding == "" || proof.Binding != DocumentSessionBinding(r) {
		return r.Context(), false
	}
	return context.WithValue(r.Context(), recoveryLoginContext{}, proof), true
}

func confirmCurrentPassword(ctx context.Context, a Account, password string) error {
	ref, ok, err := Authenticate(ctx, a.Email, password)
	if err != nil {
		return err
	}
	if !ok || !ref.sameSecurityState(a) {
		return ErrInvalid
	}
	return nil
}

func confirmFactorManagement(ctx context.Context, a Account, password, code string, s Settings) error {
	if proof, ok := ctx.Value(recoveryLoginContext{}).(recoveryLogin); ok && code == "" && proof.valid(a, date.Now(ctx)) {
		return confirmCurrentPassword(ctx, a, password)
	}
	return RequireFresh(ctx, a, password, code, ReauthID(a), s)
}

func RemainingCodes(ctx context.Context, accountID int64) (int, error) {
	return securityTableQuery(ctx, AdminCodes).WhereEq(accountIDField, accountID).WhereNull("used_at").Count(ctx)
}

// RegenerateCodes retires all prior codes, sessions and version-bound
// credentials in one transaction. The enrolled factor is unchanged.
func RegenerateCodes(ctx context.Context, s Settings, a Account, password, code string) ([]string, error) {
	if !s.MFAOn() {
		return nil, ErrUnavailable
	}
	ctx = WithOperation(ctx)
	var codes []string
	err := accountSecurityUpdate(ctx, a, func(tx context.Context) error {
		factor, err := ReadFactor(tx, a.ID)
		if err != nil {
			return err
		}
		if factor.Kind != FactorTOTP && factor.Kind != FactorEmail {
			return ErrUnavailable
		}
		if err := confirmFactorManagement(tx, a, password, code, s); err != nil {
			return err
		}
		codes, err = newRecoveryCodes(tx, a.ID)
		if err != nil {
			return err
		}
		if err := bumpVersion(tx, a, db.Values{}); err != nil {
			return err
		}
		return changed(tx, s, a, "recovery_codes_regenerated")
	})
	if err != nil {
		return nil, err
	}
	LogSecurity(ctx, "recovery_codes_regenerated", "accepted")
	return codes, nil
}

// CheckFactorProof also protects a GET that would reveal a pending setup key.
func CheckFactorProof(ctx context.Context, a Account, id string) error {
	current, err := Find(ctx, a.ID)
	if err != nil {
		return err
	}
	if !current.sameSecurityState(a) {
		return ErrInvalid
	}
	_, err = liveProof(ctx, a, id, "factor")
	return err
}

func CancelFactor(ctx context.Context, a Account, id string) error {
	return accountSecurityUpdate(ctx, a, func(tx context.Context) error {
		proof, err := liveProof(tx, a, id, "factor")
		if errors.Is(err, ErrExpired) || db.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return deleteProof(tx, proof)
	})
}
