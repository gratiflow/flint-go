package models

import (
	"strconv"

	"go.laravel.com/auth"
	"go.laravel.com/crypt"
)

// User is the example application's session identity.
type User struct {
	ID            int64
	Email         string
	Password      string
	RememberToken *string
	TwoFactor     *crypt.Encrypted[auth.TwoFactorCredentials] `json:"-"`
	TeamID        int64
	Admin         bool
}

// Preserve the existing decimal session ID when moving to Laravel's typed auth.
func (u User) AuthIdentifier() string { return strconv.FormatInt(u.ID, 10) }
func (u User) AuthPassword() string   { return u.Password }
func (u User) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}

func (u User) TwoFactorAccount() string { return u.Email }
func (u User) TwoFactorCredentials() *auth.TwoFactorCredentials {
	if u.TwoFactor == nil {
		return nil
	}
	return &u.TwoFactor.Value
}
