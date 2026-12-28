package user

import (
	"encoding/json"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
)

// PasskeyStatusResponse tells a client whether to offer passkeys at all.
type PasskeyStatusResponse struct {
	Enabled bool `json:"enabled"`
}

// PasskeyChallenge names one ceremony. The token is single-use and is sent back with the
// authenticator's answer.
type PasskeyChallenge struct {
	ChallengeToken string `json:"challenge_token"`
	ExpiresIn      int64  `json:"expires_in"`
}

// PasskeyRegistrationOptionsResponse carries PublicKeyCredentialCreationOptionsJSON.
type PasskeyRegistrationOptionsResponse struct {
	PasskeyChallenge
	PublicKey protocol.PublicKeyCredentialCreationOptions `json:"public_key"`
}

// PasskeyAssertionOptionsResponse carries PublicKeyCredentialRequestOptionsJSON.
type PasskeyAssertionOptionsResponse struct {
	PasskeyChallenge
	PublicKey protocol.PublicKeyCredentialRequestOptions `json:"public_key"`
}

// PasskeyRegistrationRequest completes a registration. Credential is RegistrationResponseJSON.
// Without a name the passkey is named after the device it was added from.
type PasskeyRegistrationRequest struct {
	ChallengeToken string          `json:"challenge_token" binding:"required,max=128"`
	Name           string          `json:"name" binding:"omitempty,max=64"`
	Credential     json.RawMessage `json:"credential" binding:"required,max=65536"`
}

// PasskeyAssertionRequest completes a sign-in or an identity confirmation. Credential is
// AuthenticationResponseJSON.
type PasskeyAssertionRequest struct {
	ChallengeToken string          `json:"challenge_token" binding:"required,max=128"`
	Credential     json.RawMessage `json:"credential" binding:"required,max=65536"`
}

// PasskeyRenameRequest changes a passkey's label.
type PasskeyRenameRequest struct {
	Name string `json:"name" binding:"required,max=64"`
}

// PasskeyResponse is what an account sees of its own passkey. It has no credential ID or key.
type PasskeyResponse struct {
	ID         uint       `json:"id"`
	Name       string     `json:"name"`
	Synced     bool       `json:"synced"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func newPasskeyResponse(record *PasskeyCredentialPO) *PasskeyResponse {
	return &PasskeyResponse{
		ID:         record.ID,
		Name:       record.Name,
		Synced:     record.BackupState,
		CreatedAt:  record.CreatedAt,
		LastUsedAt: record.LastUsedAt,
	}
}

func hashPasskeyChallengeToken(token string) string {
	return crypto.SHA256Hex(token)
}
