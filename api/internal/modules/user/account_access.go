package user

import (
	"context"
	"fmt"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

// accountAccess decides whether an account can still be entered. Removing a passkey or an identity
// asks it after the removal, inside the transaction that holds the account row, so two removals at
// once cannot each count on the other's credential.
type accountAccess struct {
	repo            *repository
	mailer          UserMailer
	passkeysEnabled bool
	providerSlugs   []string
}

// NewAccountAccess builds the rule from what this deployment has turned on.
func NewAccountAccess(repo *repository, mailer UserMailer, cfg *config.Config) *accountAccess {
	access := &accountAccess{repo: repo, mailer: mailer}
	if cfg != nil {
		access.passkeysEnabled = cfg.Authentication.Passkey.RPID != ""
		for _, provider := range cfg.Authentication.SignInProviders() {
			access.providerSlugs = append(access.providerSlugs, provider.Slug)
		}
	}
	return access
}

// requireWayIn returns ErrLastSignInMethod unless at least one of these remains:
//   - a password its holder knows;
//   - a password reset by email: mail is configured and the holder proved the address. An unproven
//     address may be mistyped or belong to someone else, so it does not count;
//   - a passkey, while passkeys are on;
//   - an identity whose provider is on.
func (a *accountAccess) requireWayIn(ctx context.Context, userID uint) error {
	if a == nil || a.repo == nil {
		return domain.ErrServiceUnavailable
	}
	db, err := a.repo.withContext(ctx)
	if err != nil {
		return err
	}
	var account UserPO
	if err := db.Select("id", "password_unusable", "email_verified_at").First(&account, userID).Error; err != nil {
		return currentUserLookupError(err)
	}
	if !account.PasswordUnusable {
		return nil
	}
	if account.EmailVerifiedAt != nil && a.mailer != nil && a.mailer.IsConfigured() {
		return nil
	}
	remaining := int64(0)
	if a.passkeysEnabled {
		if err := db.Model(&PasskeyCredentialPO{}).Where("user_id = ?", userID).Count(&remaining).Error; err != nil {
			return fmt.Errorf("count passkeys: %w", err)
		}
	}
	if remaining == 0 && len(a.providerSlugs) > 0 {
		if err := db.Model(&UserIdentityPO{}).
			Where("user_id = ? AND provider_slug IN ?", userID, a.providerSlugs).Count(&remaining).Error; err != nil {
			return fmt.Errorf("count identities: %w", err)
		}
	}
	if remaining == 0 {
		return domain.ErrLastSignInMethod
	}
	return nil
}
