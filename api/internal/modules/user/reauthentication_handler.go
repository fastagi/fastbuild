package user

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// RequireRecentAuthentication guards a sensitive route: the presented session must have proved its
// holder within the last 15 minutes, by signing in or through POST /v1/auth/reauthentication.
// Register it on routes behind the "auth" middleware. Credentials that are not user sessions, such
// as API keys, never pass.
func RequireRecentAuthentication() gin.HandlerFunc {
	return func(c *gin.Context) {
		if requireRecentAuthentication(c, time.Now()) {
			c.Next()
		}
	}
}

// Reauthenticate confirms the current password, and the second factor when MFA is enabled, for the
// presented session.
//
// A rejected confirmation is 403, not 401: the session is still valid, and clients treat 401 as a
// session that ended.
func (h *Handler) Reauthenticate(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	var req ReauthenticationRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	if h.reauthentication == nil {
		response.HandleError(c, "Reauthentication unavailable", domain.ErrServiceUnavailable)
		return
	}
	resp, err := h.reauthentication.Reauthenticate(c.Request.Context(), userID, sessionID, &req)
	switch {
	case errors.Is(err, domain.ErrInvalidCredentials):
		response.AbortWithCode(c, http.StatusForbidden, domain.CodeInvalidCredentials, "Identity could not be confirmed")
	case errors.Is(err, domain.ErrMFARequired):
		response.AbortWithCode(c, http.StatusForbidden, domain.CodeMFARequired, "A second factor is required")
	case err != nil:
		response.HandleError(c, "Failed to confirm identity", err)
	default:
		response.Success(c, resp)
	}
}
