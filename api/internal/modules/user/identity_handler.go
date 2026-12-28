package user

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// ListIdentities returns the provider accounts that can sign in to the authenticated user's account.
// fastbuild:bounded-list max=100 reason=an account holds about one identity per configured provider
func (h *Handler) ListIdentities(c *gin.Context) {
	userID, ok := handler.GetUserID(c)
	if !ok {
		return
	}
	if h.sso == nil {
		response.HandleError(c, "SSO service unavailable", domain.ErrServiceUnavailable)
		return
	}
	identities, err := h.sso.ListIdentities(c.Request.Context(), userID)
	if err != nil {
		response.HandleError(c, "Failed to list connected accounts", err)
		return
	}
	response.Success(c, identities)
}

// StartIdentityConnection starts connecting a provider account to the authenticated account.
func (h *Handler) StartIdentityConnection(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	var req SSOOIDCStartRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	if h.sso == nil {
		response.HandleError(c, "SSO service unavailable", domain.ErrServiceUnavailable)
		return
	}
	resp, err := h.sso.StartConnect(c.Request.Context(), userID, sessionID, &req)
	if err != nil {
		handleConnectionError(c, "Failed to start connecting the account", err)
		return
	}
	response.Success(c, resp)
}

// ConnectIdentity completes a connection started by the same session and browser.
func (h *Handler) ConnectIdentity(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	var req SSOOIDCCallbackRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	if h.sso == nil {
		response.HandleError(c, "SSO service unavailable", domain.ErrServiceUnavailable)
		return
	}
	resp, err := h.sso.FinishConnect(c.Request.Context(), userID, sessionID, &req)
	if err != nil {
		handleConnectionError(c, "Failed to connect the account", err)
		return
	}
	response.Created(c, resp)
}

// DisconnectIdentity removes one provider account from the authenticated account.
func (h *Handler) DisconnectIdentity(c *gin.Context) {
	userID, ok := handler.GetUserID(c)
	if !ok {
		return
	}
	id, ok := handler.ParseID(c, "id")
	if !ok {
		return
	}
	if h.sso == nil {
		response.HandleError(c, "SSO service unavailable", domain.ErrServiceUnavailable)
		return
	}
	if err := h.sso.Disconnect(c.Request.Context(), userID, id); err != nil {
		response.HandleError(c, "Failed to disconnect the account", err)
		return
	}
	response.NoContent(c)
}

// handleConnectionError answers a failed provider flow with 400 where sign-in uses 401: the session
// is still valid, and clients treat 401 as a session that ended.
func handleConnectionError(c *gin.Context, message string, err error) {
	switch {
	case errors.Is(err, domain.ErrSSOStateInvalid):
		response.AbortWithCode(c, http.StatusBadRequest, domain.CodeSSOStateInvalid, message)
	case errors.Is(err, domain.ErrSSOExchangeFailed):
		response.AbortWithCode(c, http.StatusBadRequest, domain.CodeSSOExchangeFailed, message)
	default:
		response.HandleError(c, message, err)
	}
}
