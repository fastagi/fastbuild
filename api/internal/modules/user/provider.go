package user

import (
	"github.com/google/wire"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
	"github.com/fastagi/fastbuild/api/internal/starter/assembly"
)

// ProviderSet is the provider set for this module
// It binds concrete implementations to domain interfaces
var ProviderSet = wire.NewSet(
	NewRepository,
	wire.Bind(new(domain.UserRepository), new(*repository)),
	wire.Bind(new(userRepository), new(*repository)),
	wire.Bind(new(passwordResetStore), new(*repository)),
	NewSessionService,
	wire.Bind(new(authenticationSessionIssuer), new(*SessionService)),
	wire.Bind(new(domain.AuthenticationSessionMaintainer), new(*SessionService)),
	wire.Bind(new(domain.SessionAuthenticator), new(*SessionService)),
	wire.Bind(new(domain.SessionRevoker), new(*SessionService)),
	wire.Bind(new(domain.SessionVerifier), new(*SessionService)),
	NewUserMailer,
	NewAccountDeletionPolicy,
	NewCredentialRevocationPolicy,
	ProvideService,
	wire.Bind(new(AuthService), new(*service)),
	wire.Bind(new(ProfileService), new(*service)),
	wire.Bind(new(ReauthenticationService), new(*service)),
	wire.Bind(new(UserQueryService), new(*service)),
	wire.Bind(new(Service), new(*service)),
	wire.Bind(new(domain.CredentialSignIn), new(*service)),
	wire.Bind(new(domain.UserAdministrator), new(*service)),
	NewAuthAbuseGuard,
	NewMFARepository,
	wire.Bind(new(mfaRepository), new(*mfaRepo)),
	NewMFAService,
	wire.Bind(new(MFAService), new(*mfaService)),
	wire.Bind(new(domain.MFASecretReencrypter), new(*mfaService)),
	NewAccountAccess,
	NewPasskeyService,
	NewSSORepository,
	wire.Bind(new(ssoRepository), new(*ssoRepo)),
	NewOIDCClient,
	NewSSOService,
	wire.Bind(new(SSOService), new(*ssoService)),
	NewHandler,
)

// NewUserMailer adapts the shared mailer to the user module email seam with user-owned templates.
func NewUserMailer(service *email.Service) UserMailer {
	return newUserMailer(service)
}

// NewStarterManifest describes how the user starter participates in the default scaffold.
func NewStarterManifest(handler *Handler) assembly.StarterManifest {
	return assembly.NewStaticStarterManifest(
		config.StarterUser,
		assembly.WithStarterSummary("Registration, sign-in, revocable sessions, profile, and password reset."),
		assembly.WithStarterModule(handler),
		assembly.WithStarterMigrationNames(
			"2025_06_18_000000_create_users_table",
			"2026_04_27_000000_create_password_reset_tokens_table",
			"2026_04_27_000001_add_unique_index_to_users_username",
			"2026_04_27_000003_create_authentication_sessions_table",
			"2026_10_04_000000_add_audience_to_authentication_sessions",
			"2026_11_24_000000_add_native_refresh_to_authentication_sessions",
			"2026_11_24_010000_add_mfa_and_sso_tables",
			"2026_12_27_000000_add_user_email_verified_at",
			"2026_12_27_000100_add_authenticated_at_to_authentication_sessions",
			"2026_12_27_050000_add_device_to_authentication_sessions",
			"2026_12_28_000000_create_passkey_tables",
			"2026_12_28_010000_add_social_identity_columns",
			"2025_06_18_000001_seed_default_users",
		),
		assembly.WithStarterSeederNames("users"),
	)
}
