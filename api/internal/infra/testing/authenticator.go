package testing

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"slices"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/stretchr/testify/require"
)

const (
	authenticatorFlagPresent        = 0x01
	authenticatorFlagVerified       = 0x04
	authenticatorFlagBackupEligible = 0x08
	authenticatorFlagBackupState    = 0x10
	authenticatorFlagAttested       = 0x40
)

// VirtualAuthenticator is a software WebAuthn client and authenticator for tests. It holds real
// P-256 keys and signs real client data, so the code under test verifies genuine signatures. The
// exported fields make it misbehave in one specific way at a time.
type VirtualAuthenticator struct {
	// Origin is what the browser would put in the client data.
	Origin string
	// RPID overrides the relying-party ID that the authenticator hashes. Empty uses the options.
	RPID string
	// SkipUserVerification leaves the user-verified flag unset.
	SkipUserVerification bool
	// Synced marks new credentials as backed up, which also keeps their counter at zero.
	Synced bool

	Credentials []*VirtualCredential
}

// VirtualCredential is one discoverable credential held by a VirtualAuthenticator.
type VirtualCredential struct {
	ID         []byte
	UserHandle []byte
	SignCount  uint32
	Synced     bool
	key        *ecdsa.PrivateKey
}

// NewVirtualAuthenticator returns an empty authenticator used from origin.
func NewVirtualAuthenticator(origin string) *VirtualAuthenticator {
	return &VirtualAuthenticator{Origin: origin}
}

// Register answers PublicKeyCredentialCreationOptionsJSON with RegistrationResponseJSON.
func (a *VirtualAuthenticator) Register(t testing.TB, options json.RawMessage) json.RawMessage {
	t.Helper()
	var parsed struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	require.NoError(t, json.Unmarshal(options, &parsed))
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	id := make([]byte, 32)
	_, err = rand.Read(id)
	require.NoError(t, err)
	handle, err := base64.RawURLEncoding.DecodeString(parsed.User.ID)
	require.NoError(t, err)
	credential := &VirtualCredential{ID: id, UserHandle: handle, Synced: a.Synced, key: key}
	response := a.attest(t, credential, parsed.Challenge, parsed.RP.ID)
	a.Credentials = append(a.Credentials, credential)
	return response
}

// ReRegister answers creation options with a credential the authenticator already has, as a client
// that ignores excludeCredentials would.
func (a *VirtualAuthenticator) ReRegister(
	t testing.TB,
	options json.RawMessage,
	credential *VirtualCredential,
) json.RawMessage {
	t.Helper()
	var parsed struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
	}
	require.NoError(t, json.Unmarshal(options, &parsed))
	return a.attest(t, credential, parsed.Challenge, parsed.RP.ID)
}

func (a *VirtualAuthenticator) attest(
	t testing.TB,
	credential *VirtualCredential,
	challenge, rpID string,
) json.RawMessage {
	t.Helper()
	point, err := credential.key.PublicKey.Bytes()
	require.NoError(t, err)
	// COSE_Key: kty EC2, alg ES256, crv P-256, x, y.
	publicKey, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	require.NoError(t, err)

	attested := make([]byte, 16, 16+2+len(credential.ID)+len(publicKey)) // zero AAGUID
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(credential.ID)))
	attested = append(append(attested, credential.ID...), publicKey...)
	authenticatorData := append(a.authenticatorData(credential, rpID, authenticatorFlagAttested), attested...)
	attestation, err := webauthncbor.Marshal(map[string]any{
		"fmt": "none", "attStmt": map[string]any{}, "authData": authenticatorData,
	})
	require.NoError(t, err)
	return marshalCredential(t, credential.ID, map[string]any{
		"clientDataJSON":    encodeBase64URL(a.clientData(t, "webauthn.create", challenge)),
		"attestationObject": encodeBase64URL(attestation),
		"transports":        []string{"internal", "hybrid"},
	})
}

// Assert answers PublicKeyCredentialRequestOptionsJSON with AuthenticationResponseJSON, signed by
// credential.
func (a *VirtualAuthenticator) Assert(
	t testing.TB,
	options json.RawMessage,
	credential *VirtualCredential,
) json.RawMessage {
	t.Helper()
	var parsed struct {
		Challenge string `json:"challenge"`
		RPID      string `json:"rpId"`
	}
	require.NoError(t, json.Unmarshal(options, &parsed))
	if !credential.Synced {
		credential.SignCount++
	}
	authenticatorData := a.authenticatorData(credential, parsed.RPID, 0)
	clientData := a.clientData(t, "webauthn.get", parsed.Challenge)
	clientDataHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(slices.Concat(authenticatorData, clientDataHash[:]))
	signature, err := ecdsa.SignASN1(rand.Reader, credential.key, digest[:])
	require.NoError(t, err)
	return marshalCredential(t, credential.ID, map[string]any{
		"clientDataJSON":    encodeBase64URL(clientData),
		"authenticatorData": encodeBase64URL(authenticatorData),
		"signature":         encodeBase64URL(signature),
		"userHandle":        encodeBase64URL(credential.UserHandle),
	})
}

func (a *VirtualAuthenticator) authenticatorData(credential *VirtualCredential, rpID string, flags byte) []byte {
	if a.RPID != "" {
		rpID = a.RPID
	}
	flags |= authenticatorFlagPresent
	if !a.SkipUserVerification {
		flags |= authenticatorFlagVerified
	}
	if credential.Synced {
		flags |= authenticatorFlagBackupEligible | authenticatorFlagBackupState
	}
	hash := sha256.Sum256([]byte(rpID))
	return binary.BigEndian.AppendUint32(append(hash[:], flags), credential.SignCount)
}

func (a *VirtualAuthenticator) clientData(t testing.TB, ceremony, challenge string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"type": ceremony, "challenge": challenge, "origin": a.Origin, "crossOrigin": false,
	})
	require.NoError(t, err)
	return data
}

func marshalCredential(t testing.TB, id []byte, response map[string]any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"id":                      encodeBase64URL(id),
		"rawId":                   encodeBase64URL(id),
		"type":                    "public-key",
		"authenticatorAttachment": "platform",
		"clientExtensionResults":  map[string]any{},
		"response":                response,
	})
	require.NoError(t, err)
	return encoded
}

func encodeBase64URL(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}
