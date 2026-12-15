package feature

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 TOTP specifies HMAC-SHA1.
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

const operatorMFATestOrigin = "http://localhost:5173"

// operatorMFATestCode computes the RFC 6238 code an authenticator app shows at a moment.
func operatorMFATestCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	require.NoError(t, err)
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

func operatorSessionCookie(t *testing.T, response *testplatform.TestResponse) *http.Cookie {
	t.Helper()
	for _, cookie := range response.Cookies() {
		if cookie.Value != "" {
			return cookie
		}
	}
	return nil
}

// TestOperatorSignInRequiresTheSecondFactor runs the production assembly against PostgreSQL: an
// operator with TOTP enabled gets no operator session from the password alone.
func TestOperatorSignInRequiresTheSecondFactor(t *testing.T) {
	engine, db := setupAppWithDB(t, func(cfg *config.Config) {
		cfg.Operator.AllowedOrigins = []string{operatorMFATestOrigin}
		cfg.Authentication.MFAEncryptionKey = "feature-test-mfa-encryption-key-0123456789"
	}, "operator")
	// A TestCase keeps its headers and body between calls, so every request starts from a new one.
	tc := func() *testplatform.TestCase { return testplatform.NewTestCase(t, engine) }
	const password = "password123"

	registered := tc().Post("/v1/register").
		WithJSON(map[string]any{"username": "opsmfa", "email": "ops-mfa@example.com", "password": password}).
		Call().AssertCreated().JSON()
	userID := registered["data"].(map[string]any)["id"]
	require.NoError(t, db.Exec("INSERT INTO platform_operators (user_id, granted_at) VALUES (?, now())", userID).Error)

	signIn := func(fields map[string]any) *testplatform.TestResponse {
		body := map[string]any{"identifier": "opsmfa", "password": password}
		for key, value := range fields {
			body[key] = value
		}
		return tc().Post("/v1/operator/session").WithHeader("Origin", operatorMFATestOrigin).WithJSON(body).Call()
	}

	// Without a second factor the password is enough, as before.
	require.NotNil(t, operatorSessionCookie(t, signIn(nil).AssertOk()))

	// Enable TOTP on the account through the public session.
	login := tc().Post("/v1/login").
		WithJSON(map[string]any{"username": "opsmfa", "password": password}).
		Call().AssertOk().JSON()
	token := login["data"].(map[string]any)["access_token"].(string)
	enrolled := tc().Post("/v1/auth/mfa/totp/enroll").WithToken(token).Call().AssertOk().JSON()
	secret := enrolled["data"].(map[string]any)["secret"].(string)
	tc().Post("/v1/auth/mfa/totp/verify").WithToken(token).
		WithJSON(map[string]any{"code": operatorMFATestCode(t, secret, time.Now())}).
		Call().AssertOk()

	// The password alone, or with a wrong code, now yields no session cookie.
	required := signIn(nil).AssertUnauthorized().AssertJSONPath("error_code", "AUTH.MFA_REQUIRED")
	assert.Nil(t, operatorSessionCookie(t, required), "a password alone must not create an operator session")
	rejected := signIn(map[string]any{"code": "000000"}).
		AssertUnauthorized().AssertJSONPath("error_code", "AUTH.MFA_INVALID_CODE")
	assert.Nil(t, operatorSessionCookie(t, rejected))
	// One step ahead: still inside the accepted window, and never a replay of the enrollment code.
	code := operatorMFATestCode(t, secret, time.Now().Add(30*time.Second))
	signIn(map[string]any{"code": code, "password": "wrong-password"}).
		AssertUnauthorized().AssertJSONPath("error_code", "AUTH.INVALID_CREDENTIALS")

	// The right code completes sign-in, and the cookie opens the operator routes.
	completed := signIn(map[string]any{"code": code}).AssertOk().AssertJSONPath("data.operator.username", "opsmfa")
	cookie := operatorSessionCookie(t, completed)
	require.NotNil(t, cookie)
	tc().Get("/v1/operator/session").WithCookie(cookie).Call().AssertOk().
		AssertJSONPath("data.operator.username", "opsmfa")

	// A code is single use.
	signIn(map[string]any{"code": code}).AssertUnauthorized().AssertJSONPath("error_code", "AUTH.MFA_INVALID_CODE")
}
