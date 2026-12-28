package user

import (
	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// ListSessions returns the authenticated user's active sessions.
// fastbuild:bounded-list max=100 reason=the most recently used sessions of one account
func (h *Handler) ListSessions(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	sessions, err := h.sessions.ListForAccount(c.Request.Context(), userID, sessionID)
	if err != nil {
		response.HandleError(c, "Failed to list sessions", err)
		return
	}
	response.Success(c, sessions)
}

// RevokeSession ends one of the authenticated user's sessions.
func (h *Handler) RevokeSession(c *gin.Context) {
	userID, _, ok := authenticatedSession(c)
	if !ok {
		return
	}
	if err := h.sessions.RevokeForAccount(c.Request.Context(), userID, c.Param("id")); err != nil {
		response.HandleError(c, "Failed to end session", err)
		return
	}
	response.NoContent(c)
}

// RevokeOtherSessions ends every session of the authenticated user except the presented one.
func (h *Handler) RevokeOtherSessions(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	revoked, err := h.sessions.RevokeOthersForAccount(c.Request.Context(), userID, sessionID)
	if err != nil {
		response.HandleError(c, "Failed to end other sessions", err)
		return
	}
	response.Success(c, RevokeOtherSessionsResponse{RevokedCount: revoked})
}

// authenticatedSession returns the user and session the "auth" middleware accepted. A credential
// that is not a session, such as an API key, has no session and is rejected.
func authenticatedSession(c *gin.Context) (uint, string, bool) {
	sessionID, ok := authenticationSessionID(c)
	if !ok {
		response.HandleError(c, "Authentication required", domain.ErrAuthenticationRequired)
		return 0, "", false
	}
	userID, ok := handler.GetUserID(c)
	return userID, sessionID, ok
}
