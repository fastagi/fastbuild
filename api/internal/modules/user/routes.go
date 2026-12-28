package user

import (
	"github.com/fastagi/fastbuild/api/internal/infra/router"
)

// RegisterMiddleware registers the persistent authentication-session middleware.
func (h *Handler) RegisterMiddleware(r *router.Router) {
	r.MiddlewareGroup("auth", sessionAuth(h.sessions))
}

// RegisterRoutes registers the user module routes
// It uses the injected handler instance instead of creating a new one
func (h *Handler) RegisterRoutes(r *router.Router) {
	// Public routes
	h.protectPublicRoute(r.POST("/register", h.Register).Name("auth.register"), authEndpointRegister)
	h.protectPublicRoute(r.POST("/login", h.Login).Name("auth.login"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/native/login", h.NativeLogin).Name("auth.native.login"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/native/refresh", h.NativeRefresh).Name("auth.native.refresh"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/native/logout", h.NativeLogout).Name("auth.native.logout"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/mfa/challenge/verify", h.VerifyMFAChallenge).Name("auth.mfa.challenge.verify"), authEndpointLogin)
	r.GET("/auth/passkeys/status", h.GetPasskeyStatus).Name("auth.passkeys.status")
	h.protectPublicRoute(r.POST("/auth/passkeys/login/options", h.BeginPasskeyLogin).Name("auth.passkeys.login.options"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/passkeys/login", h.PasskeyLogin).Name("auth.passkeys.login"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/native/passkeys/login", h.NativePasskeyLogin).Name("auth.native.passkeys.login"), authEndpointLogin)
	h.protectPublicRoute(r.GET("/auth/sso/providers", h.ListSSOProviders).Name("auth.sso.providers"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/sso/oidc/start", h.StartSSOOIDC).Name("auth.sso.oidc.start"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/auth/sso/oidc/callback", h.CallbackSSOOIDC).Name("auth.sso.oidc.callback"), authEndpointLogin)
	h.protectPublicRoute(r.POST("/password/reset", h.RequestPasswordReset).Name("auth.password.reset.request"), authEndpointPasswordReset)
	h.protectPublicRoute(r.POST("/password/reset/confirm", h.ConfirmPasswordReset).Name("auth.password.reset.confirm"), authEndpointPasswordResetConfirm)

	// Protected routes
	r.Group("", func(auth *router.Router) {
		auth.WithMiddleware("auth")

		auth.POST("/logout", h.Logout).Name("auth.logout")

		// Multi-factor authentication (TOTP + recovery codes)
		auth.GET("/auth/mfa/status", h.GetMFAStatus).Name("auth.mfa.status")
		auth.POST("/auth/mfa/totp/enroll", h.EnrollMFATOTP).Name("auth.mfa.totp.enroll")
		auth.POST("/auth/mfa/totp/verify", h.VerifyMFATOTP).Name("auth.mfa.totp.verify")
		auth.POST("/auth/mfa/totp/disable", h.DisableMFATOTP).Name("auth.mfa.totp.disable").
			Middleware(RequireRecentAuthentication())

		// The user's own sessions, and proving again who holds the current one
		auth.GET("/auth/sessions", h.ListSessions).Name("auth.sessions.index")
		auth.DELETE("/auth/sessions/others", h.RevokeOtherSessions).Name("auth.sessions.others.destroy").
			Middleware(RequireRecentAuthentication())
		auth.DELETE("/auth/sessions/:id", h.RevokeSession).Name("auth.sessions.destroy")
		h.protectPublicRoute(auth.POST("/auth/reauthentication", h.Reauthenticate).Name("auth.reauthentication"), authEndpointLogin)
		h.protectPublicRoute(auth.POST("/auth/reauthentication/passkey/options", h.BeginPasskeyReauthentication).
			Name("auth.reauthentication.passkey.options"), authEndpointLogin)
		h.protectPublicRoute(auth.POST("/auth/reauthentication/passkey", h.PasskeyReauthentication).
			Name("auth.reauthentication.passkey"), authEndpointLogin)

		// Passkeys. Completing a registration does not check recency again: its challenge can only
		// come from the guarded options route, lives minutes, and is bound to the same session.
		auth.GET("/auth/passkeys", h.ListPasskeys).Name("auth.passkeys.index")
		auth.POST("/auth/passkeys/registration/options", h.BeginPasskeyRegistration).
			Name("auth.passkeys.registration.options").Middleware(RequireRecentAuthentication())
		auth.POST("/auth/passkeys", h.CreatePasskey).Name("auth.passkeys.store")
		auth.PATCH("/auth/passkeys/:id", h.RenamePasskey).Name("auth.passkeys.update").WhereNumber("id")
		auth.DELETE("/auth/passkeys/:id", h.DeletePasskey).Name("auth.passkeys.destroy").WhereNumber("id").
			Middleware(RequireRecentAuthentication())

		// Identities at sign-in providers. As with passkeys, completing a connection relies on its
		// state, which only the guarded route issues.
		auth.GET("/auth/identities", h.ListIdentities).Name("auth.identities.index")
		h.protectPublicRoute(auth.POST("/auth/identities/authorizations", h.StartIdentityConnection).
			Name("auth.identities.authorizations.store").Middleware(RequireRecentAuthentication()), authEndpointLogin)
		h.protectPublicRoute(auth.POST("/auth/identities", h.ConnectIdentity).
			Name("auth.identities.store"), authEndpointLogin)
		auth.DELETE("/auth/identities/:id", h.DisconnectIdentity).Name("auth.identities.destroy").
			WhereNumber("id").Middleware(RequireRecentAuthentication())

		// Profile
		auth.GET("/users/profile", h.GetProfile).Name("users.profile")
		auth.PUT("/users/profile", h.UpdateProfile).Name("users.profile.update")
		auth.PUT("/users/password", h.ChangePassword).Name("users.password.update")
		auth.DELETE("/users/account", h.DeleteAccount).Name("users.account.delete")
	})
}

func (h *Handler) protectPublicRoute(route *router.Route, endpoint authEndpoint) {
	if middleware := h.authGuard.perIPMiddleware(endpoint); middleware != nil {
		route.Middleware(middleware)
	}
}
