package crypto

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	keyRingTestOld = "key-ring-test-old-key-0123456789abcdef"
	keyRingTestNew = "key-ring-test-new-key-0123456789abcdef"
	keyRingTestAlt = "key-ring-test-alt-key-0123456789abcdef"
)

func TestKeyRingEncryptsWithCurrentKeyAndVersionedFormat(t *testing.T) {
	ring, err := NewKeyRing(keyRingTestNew, keyRingTestOld)
	require.NoError(t, err)

	first, err := ring.EncryptString("totp-secret")
	require.NoError(t, err)
	second, err := ring.EncryptString("totp-secret")
	require.NoError(t, err)

	assert.NotEqual(t, first, second, "each ciphertext uses a fresh nonce")
	assert.True(t, strings.HasPrefix(first, "fbk1."+ring.CurrentKeyID()+"."))
	assert.Equal(t, "fbk1."+ring.CurrentKeyID()+".", ring.CurrentPrefix())
	assert.Len(t, ring.CurrentKeyID(), 12)
	assert.True(t, ring.IsCurrent(first))

	plaintext, err := ring.DecryptString(first)
	require.NoError(t, err)
	assert.Equal(t, "totp-secret", plaintext)

	// Only the current key wrote it: a ring without that key cannot read it.
	oldOnly, err := NewKeyRing(keyRingTestOld)
	require.NoError(t, err)
	_, err = oldOnly.DecryptString(first)
	assert.ErrorIs(t, err, ErrUnknownKey)
}

func TestKeyRingDecryptsLegacyCiphertext(t *testing.T) {
	legacy, err := NewAESEncryptorFromString(keyRingTestOld).EncryptString("legacy-secret")
	require.NoError(t, err)
	require.NotContains(t, legacy, ".")

	for name, ring := range map[string]*KeyRing{
		"legacy key is current":  mustKeyRing(t, keyRingTestOld),
		"legacy key is previous": mustKeyRing(t, keyRingTestNew, keyRingTestOld),
		"legacy key is last":     mustKeyRing(t, keyRingTestNew, keyRingTestAlt, keyRingTestOld),
	} {
		t.Run(name, func(t *testing.T) {
			plaintext, readErr := ring.DecryptString(legacy)
			require.NoError(t, readErr)
			assert.Equal(t, "legacy-secret", plaintext)
			assert.False(t, ring.IsCurrent(legacy), "a legacy ciphertext always needs re-encryption")
		})
	}

	_, err = mustKeyRing(t, keyRingTestNew, keyRingTestAlt).DecryptString(legacy)
	assert.ErrorIs(t, err, ErrDecryptionFailed)
}

func TestKeyRingRotationRoundTrip(t *testing.T) {
	before := mustKeyRing(t, keyRingTestOld)
	stored, err := before.EncryptString("rotating-secret")
	require.NoError(t, err)

	// Step 1: the new key becomes current and the old key stays readable.
	during := mustKeyRing(t, keyRingTestNew, keyRingTestOld)
	plaintext, err := during.DecryptString(stored)
	require.NoError(t, err)
	assert.Equal(t, "rotating-secret", plaintext)
	assert.False(t, during.IsCurrent(stored))

	// Step 2: re-encryption moves the value to the current key and is idempotent.
	moved, changed, err := during.ReencryptString(stored)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, during.IsCurrent(moved))
	again, changed, err := during.ReencryptString(moved)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, moved, again)

	// Step 3: the old key is removed. Re-encrypted data stays readable; data left behind does not.
	after := mustKeyRing(t, keyRingTestNew)
	plaintext, err = after.DecryptString(moved)
	require.NoError(t, err)
	assert.Equal(t, "rotating-secret", plaintext)
	_, err = after.DecryptString(stored)
	assert.ErrorIs(t, err, ErrUnknownKey)
	_, _, err = after.ReencryptString(stored)
	assert.ErrorIs(t, err, ErrUnknownKey)
}

// TestKeyRingSupportsRollingDeploys walks the documented rollout. During each deploy two adjacent
// configurations run side by side, and each must read what the other writes.
func TestKeyRingSupportsRollingDeploys(t *testing.T) {
	stages := []struct {
		name string
		ring *KeyRing
	}{
		{"old key only", mustKeyRing(t, keyRingTestOld)},
		{"new key readable, old key writes", mustKeyRing(t, keyRingTestOld, keyRingTestNew)},
		{"new key writes, old key readable", mustKeyRing(t, keyRingTestNew, keyRingTestOld)},
	}
	for index := 1; index < len(stages); index++ {
		older, newer := stages[index-1], stages[index]
		t.Run(older.name+" beside "+newer.name, func(t *testing.T) {
			for _, pair := range [][2]*KeyRing{{older.ring, newer.ring}, {newer.ring, older.ring}} {
				ciphertext, err := pair[0].EncryptString("rolling-secret")
				require.NoError(t, err)
				plaintext, err := pair[1].DecryptString(ciphertext)
				require.NoError(t, err)
				assert.Equal(t, "rolling-secret", plaintext)
			}
		})
	}

	// Skipping the middle stage is what breaks: an old process cannot read the new key's writes.
	ciphertext, err := stages[2].ring.EncryptString("rolling-secret")
	require.NoError(t, err)
	_, err = stages[0].ring.DecryptString(ciphertext)
	assert.ErrorIs(t, err, ErrUnknownKey)
}

func TestKeyRingReencryptsLegacyCiphertextUnderTheSameKey(t *testing.T) {
	legacy, err := NewAESEncryptorFromString(keyRingTestOld).EncryptString("legacy-secret")
	require.NoError(t, err)
	ring := mustKeyRing(t, keyRingTestOld)

	moved, changed, err := ring.ReencryptString(legacy)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, ring.IsCurrent(moved))
	plaintext, err := ring.DecryptString(moved)
	require.NoError(t, err)
	assert.Equal(t, "legacy-secret", plaintext)
}

func TestKeyRingRejectsTamperedCiphertext(t *testing.T) {
	ring := mustKeyRing(t, keyRingTestNew, keyRingTestOld)
	ciphertext, err := ring.EncryptString("tamper-target")
	require.NoError(t, err)
	header, encoded, found := strings.Cut(strings.TrimPrefix(ciphertext, "fbk1."), ".")
	require.True(t, found)
	body, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)

	flip := func(index int) string {
		changed := append([]byte(nil), body...)
		changed[index] ^= 0x01
		return "fbk1." + header + "." + base64.StdEncoding.EncodeToString(changed)
	}
	for name, value := range map[string]string{
		"nonce":      flip(0),
		"ciphertext": flip(12),
		"tag":        flip(len(body) - 1),
		"truncated":  "fbk1." + header + "." + base64.StdEncoding.EncodeToString(body[:len(body)-1]),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ring.DecryptString(value)
			assert.ErrorIs(t, err, ErrDecryptionFailed)
		})
	}

	t.Run("header rewritten to another ring key", func(t *testing.T) {
		previousID := mustKeyRing(t, keyRingTestOld).CurrentKeyID()
		_, err := ring.DecryptString("fbk1." + previousID + "." + encoded)
		assert.ErrorIs(t, err, ErrDecryptionFailed, "the header is authenticated")
	})
	t.Run("header rewritten to an unknown key", func(t *testing.T) {
		_, err := ring.DecryptString("fbk1.000000000000." + encoded)
		assert.ErrorIs(t, err, ErrUnknownKey)
	})
	t.Run("header stripped to the legacy format", func(t *testing.T) {
		_, err := ring.DecryptString(encoded)
		assert.ErrorIs(t, err, ErrDecryptionFailed, "a versioned body is not a valid legacy ciphertext")
	})
	t.Run("legacy ciphertext modified", func(t *testing.T) {
		legacy, err := NewAESEncryptorFromString(keyRingTestOld).Encrypt([]byte("legacy"))
		require.NoError(t, err)
		legacy[len(legacy)-1] ^= 0x01
		_, err = ring.DecryptString(base64.StdEncoding.EncodeToString(legacy))
		assert.ErrorIs(t, err, ErrDecryptionFailed)
	})
}

func TestKeyRingRejectsMalformedCiphertext(t *testing.T) {
	ring := mustKeyRing(t, keyRingTestNew)
	for name, value := range map[string]string{
		"empty":             "",
		"not base64":        "not base64!",
		"missing body":      "fbk1." + ring.CurrentKeyID(),
		"empty body":        "fbk1." + ring.CurrentKeyID() + ".",
		"short key id":      "fbk1.abc.AAAA",
		"uppercase key id":  "fbk1.ABCDEF012345.AAAA",
		"body not base64":   "fbk1." + ring.CurrentKeyID() + ".***",
		"unknown format":    "fbk2." + ring.CurrentKeyID() + ".AAAA",
		"extra dot in body": "fbk1." + ring.CurrentKeyID() + ".AAAA.AAAA",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ring.DecryptString(value)
			assert.ErrorIs(t, err, ErrInvalidCiphertext)
		})
	}
}

func TestNewKeyRingRejectsEmptyAndRepeatedKeys(t *testing.T) {
	for name, keys := range map[string][]string{
		"empty current":             {""},
		"blank current":             {"   "},
		"empty previous":            {keyRingTestNew, ""},
		"previous repeats current":  {keyRingTestNew, keyRingTestNew},
		"previous repeats previous": {keyRingTestNew, keyRingTestOld, keyRingTestOld},
	} {
		t.Run(name, func(t *testing.T) {
			ring, err := NewKeyRing(keys[0], keys[1:]...)
			require.ErrorIs(t, err, ErrKeyRingKey)
			assert.Nil(t, ring)
			for _, key := range keys {
				if strings.TrimSpace(key) != "" {
					assert.NotContains(t, err.Error(), key)
				}
			}
		})
	}
}

func TestKeyRingNeverPrintsKeyMaterial(t *testing.T) {
	ring := mustKeyRing(t, keyRingTestNew, keyRingTestOld)
	for _, printed := range []string{
		fmt.Sprintf("%v", ring),
		fmt.Sprintf("%+v", ring),
		fmt.Sprintf("%#v", ring),
		ring.String(),
		ring.LogValue().String(),
		slog.AnyValue(ring).Resolve().String(),
	} {
		assert.Equal(t, "crypto.KeyRing{current:"+ring.CurrentKeyID()+" previous:1}", printed)
	}
	assert.NotEqual(t, ring.CurrentKeyID(), mustKeyRing(t, keyRingTestOld).CurrentKeyID())
	assert.Equal(t, 2, ring.Size())
}

func TestNilKeyRingFailsClosed(t *testing.T) {
	var ring *KeyRing
	_, err := ring.EncryptString("secret")
	assert.ErrorIs(t, err, ErrInvalidKey)
	_, err = ring.DecryptString("AAAA")
	assert.ErrorIs(t, err, ErrInvalidKey)
	assert.False(t, ring.IsCurrent("fbk1..AAAA"))
	assert.Empty(t, ring.CurrentPrefix())
	assert.Zero(t, ring.Size())
}

func mustKeyRing(t *testing.T, current string, previous ...string) *KeyRing {
	t.Helper()
	ring, err := NewKeyRing(current, previous...)
	require.NoError(t, err)
	return ring
}
