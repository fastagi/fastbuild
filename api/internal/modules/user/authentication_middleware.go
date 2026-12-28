package user

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

const (
	authenticationSessionContextKey = "authentication_session_id"
	authenticatedAtContextKey       = "authentication_authenticated_at"
)

// recentAuthenticationWindow is how long after its holder last proved who they are a session may
// perform sensitive actions. A stolen session older than this cannot perform them.
const recentAuthenticationWindow = 15 * time.Minute

// requireRecentAuthentication guards a sensitive action: the session's holder must have signed in or
// confirmed their identity within recentAuthenticationWindow. Otherwise it answers
// AUTH.REAUTHENTICATION_REQUIRED and reports false; the client confirms or signs in again and
// repeats the request.
func requireRecentAuthentication(c *gin.Context, now time.Time) bool {
	value, _ := c.Get(authenticatedAtContextKey)
	authenticatedAt, ok := value.(time.Time)
	if ok && now.Sub(authenticatedAt) <= recentAuthenticationWindow {
		return true
	}
	response.AbortWithCode(c, http.StatusForbidden, domain.CodeReauthenticationRequired, "Confirm your identity to continue")
	return false
}

// sessionAuth resolves an opaque bearer credential through the user starter's session authority.
func sessionAuth(authenticator domain.SessionAuthenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		if authenticator == nil {
			response.AbortWithCode(
				c,
				http.StatusServiceUnavailable,
				response.ErrorCodeServiceUnavailable,
				"Authentication service unavailable",
			)
			return
		}

		credential, ok := bearerCredential(c.GetHeader("Authorization"))
		if !ok {
			response.AbortWithCode(
				c,
				http.StatusUnauthorized,
				response.ErrorCodeUnauthorized,
				"Authentication required",
			)
			return
		}

		identity, err := authenticator.Authenticate(c.Request.Context(), credential)
		if err != nil || identity == nil {
			switch {
			case errors.Is(err, domain.ErrServiceUnavailable):
				response.AbortWithCode(
					c,
					http.StatusServiceUnavailable,
					response.ErrorCodeServiceUnavailable,
					"Authentication service unavailable",
				)
			case errors.Is(err, domain.ErrAccountDisabled):
				response.AbortWithCode(
					c,
					http.StatusForbidden,
					domain.CodeAccountDisabled,
					"Account access is disabled",
				)
			default:
				response.AbortWithCode(
					c,
					http.StatusUnauthorized,
					response.ErrorCodeUnauthorized,
					"Authentication required",
				)
			}
			return
		}

		c.Set("userID", identity.UserID)
		c.Set("username", identity.Username)
		c.Set(authenticationSessionContextKey, identity.SessionID)
		if identity.AuthenticatedAt != nil {
			c.Set(authenticatedAtContextKey, *identity.AuthenticatedAt)
		}
		c.Next()
	}
}

// AuthenticatedSessionID returns the ID of the session the "auth" middleware accepted, for a
// starter that must re-check it with domain.SessionVerifier while a long response is open.
func AuthenticatedSessionID(c *gin.Context) (string, bool) {
	return authenticationSessionID(c)
}

func authenticationSessionID(c *gin.Context) (string, bool) {
	if c == nil {
		return "", false
	}
	value, ok := c.Get(authenticationSessionContextKey)
	if !ok {
		return "", false
	}
	sessionID, ok := value.(string)
	return sessionID, ok && sessionID != ""
}

func bearerCredential(header string) (string, bool) {
	header = strings.TrimSpace(header)
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	credential := strings.TrimSpace(parts[1])
	if credential == "" || strings.ContainsAny(credential, " \t\r\n") {
		return "", false
	}
	return credential, true
}
