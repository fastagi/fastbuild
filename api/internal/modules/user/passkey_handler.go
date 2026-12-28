package user

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// GetPasskeyStatus reports whether this deployment offers passkeys. It reads configuration only
// and says nothing about any account.
func (h *Handler) GetPasskeyStatus(c *gin.Context) {
	response.Success(c, PasskeyStatusResponse{Enabled: h.passkeys.Enabled()})
}

// BeginPasskeyLogin starts a sign-in with a passkey. It takes no identifier.
func (h *Handler) BeginPasskeyLogin(c *gin.Context) {
	resp, err := h.passkeys.BeginSignIn(c.Request.Context())
	if err != nil {
		response.HandleError(c, "Failed to start passkey sign-in", err)
		return
	}
	response.Success(c, resp)
}

// PasskeyLogin completes a passkey sign-in with a browser session.
func (h *Handler) PasskeyLogin(c *gin.Context) {
	var req PasskeyAssertionRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	resp, err := h.passkeys.SignIn(sessionDeviceContext(c), &req)
	if err != nil {
		response.HandleError(c, "Login failed", err)
		return
	}
	c.Set("userID", resp.User.ID)
	response.Success(c, resp)
}

// NativePasskeyLogin completes a passkey sign-in with a native token pair.
func (h *Handler) NativePasskeyLogin(c *gin.Context) {
	var req PasskeyAssertionRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	resp, err := h.passkeys.NativeSignIn(sessionDeviceContext(c), &req)
	if err != nil {
		response.HandleError(c, "Login failed", err)
		return
	}
	c.Set("userID", resp.User.ID)
	response.Success(c, resp)
}

// ListPasskeys returns the authenticated user's passkeys.
// fastbuild:bounded-list max=50 reason=an account cannot register more than AUTH_PASSKEY_MAX_PER_USER
func (h *Handler) ListPasskeys(c *gin.Context) {
	userID, ok := handler.GetUserID(c)
	if !ok {
		return
	}
	passkeys, err := h.passkeys.List(c.Request.Context(), userID)
	if err != nil {
		response.HandleError(c, "Failed to list passkeys", err)
		return
	}
	response.Success(c, passkeys)
}

// BeginPasskeyRegistration starts adding a passkey to the authenticated account.
func (h *Handler) BeginPasskeyRegistration(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	resp, err := h.passkeys.BeginRegistration(c.Request.Context(), userID, sessionID)
	if err != nil {
		response.HandleError(c, "Failed to start passkey registration", err)
		return
	}
	response.Success(c, resp)
}

// CreatePasskey completes a registration started by the same session.
func (h *Handler) CreatePasskey(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	var req PasskeyRegistrationRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	resp, err := h.passkeys.FinishRegistration(sessionDeviceContext(c), userID, sessionID, &req)
	if err != nil {
		response.HandleError(c, "Failed to register passkey", err)
		return
	}
	response.Created(c, resp)
}

// RenamePasskey changes the label of one of the authenticated user's passkeys.
func (h *Handler) RenamePasskey(c *gin.Context) {
	userID, ok := handler.GetUserID(c)
	if !ok {
		return
	}
	id, ok := handler.ParseID(c, "id")
	if !ok {
		return
	}
	var req PasskeyRenameRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	resp, err := h.passkeys.Rename(c.Request.Context(), userID, id, req.Name)
	if err != nil {
		response.HandleError(c, "Failed to rename passkey", err)
		return
	}
	response.Success(c, resp)
}

// DeletePasskey removes one of the authenticated user's passkeys.
func (h *Handler) DeletePasskey(c *gin.Context) {
	userID, ok := handler.GetUserID(c)
	if !ok {
		return
	}
	id, ok := handler.ParseID(c, "id")
	if !ok {
		return
	}
	if err := h.passkeys.Delete(c.Request.Context(), userID, id); err != nil {
		response.HandleError(c, "Failed to delete passkey", err)
		return
	}
	response.NoContent(c)
}

// BeginPasskeyReauthentication starts confirming identity with a passkey.
func (h *Handler) BeginPasskeyReauthentication(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	resp, err := h.passkeys.BeginConfirmation(c.Request.Context(), userID, sessionID)
	if err != nil {
		response.HandleError(c, "Failed to start identity confirmation", err)
		return
	}
	response.Success(c, resp)
}

// PasskeyReauthentication confirms identity for the presented session. As with Reauthenticate, a
// rejected confirmation is 403 because the session itself is still valid.
func (h *Handler) PasskeyReauthentication(c *gin.Context) {
	userID, sessionID, ok := authenticatedSession(c)
	if !ok {
		return
	}
	var req PasskeyAssertionRequest
	if !handler.BindJSON(c, &req) {
		return
	}
	resp, err := h.passkeys.Confirm(c.Request.Context(), userID, sessionID, &req)
	switch {
	case errors.Is(err, domain.ErrInvalidCredentials):
		response.AbortWithCode(c, http.StatusForbidden, domain.CodeInvalidCredentials, "Identity could not be confirmed")
	case err != nil:
		response.HandleError(c, "Failed to confirm identity", err)
	default:
		response.Success(c, resp)
	}
}
