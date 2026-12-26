package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Key ring ciphertext format
//
//	fbk1.<key id>.<base64(nonce || AES-256-GCM ciphertext || tag)>
//
// The key id is public: it names the key without revealing it. "fbk1.<key id>" is authenticated as
// additional data, so the header cannot be changed without failing decryption.
//
// A value without the "fbk1." prefix is a legacy ciphertext written by AESEncryptor.EncryptString:
// base64(nonce || ciphertext || tag) with no additional data. Standard base64 never contains a
// dot, so the two formats cannot be confused.
const (
	keyRingFormat    = "fbk1"
	keyRingSeparator = "."
	keyRingIDBytes   = 6
	keyRingIDLabel   = "fastbuild.keyring.key-id.v1"
)

var (
	// ErrKeyRingKey reports an empty or repeated key when a key ring is built.
	ErrKeyRingKey = errors.New("crypto: invalid key ring key")
	// ErrUnknownKey reports a ciphertext that names a key the key ring does not hold.
	ErrUnknownKey = errors.New("crypto: ciphertext was encrypted with a key that is not in the key ring")
)

type keyRingKey struct {
	id   string
	aead cipher.AEAD
}

// KeyRing encrypts with one current key and decrypts with the current key or any previous key.
// It is safe for concurrent use.
type KeyRing struct {
	keys []keyRingKey // keys[0] is the current key
}

// NewKeyRing builds a key ring from the current key and the previous keys still needed to read
// stored ciphertexts. Each key string is hashed with SHA-256 into an AES-256 key, exactly as
// NewAESEncryptorFromString does, so a key used before key rings existed keeps decrypting its data.
// Empty and repeated keys are rejected. Errors never contain key material.
func NewKeyRing(current string, previous ...string) (*KeyRing, error) {
	ring := &KeyRing{keys: make([]keyRingKey, 0, 1+len(previous))}
	seen := make(map[[sha256.Size]byte]struct{}, 1+len(previous))
	for index, value := range append([]string{current}, previous...) {
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("%w: key %d is empty", ErrKeyRingKey, index)
		}
		derived := sha256.Sum256([]byte(value))
		if _, duplicate := seen[derived]; duplicate {
			return nil, fmt.Errorf("%w: key %d repeats an earlier key", ErrKeyRingKey, index)
		}
		seen[derived] = struct{}{}
		block, err := aes.NewCipher(derived[:])
		if err != nil {
			return nil, fmt.Errorf("crypto: failed to create cipher: %w", err)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("crypto: failed to create GCM: %w", err)
		}
		ring.keys = append(ring.keys, keyRingKey{id: keyRingID(derived[:]), aead: aead})
	}
	return ring, nil
}

// keyRingID names a key without revealing it: a truncated HMAC of a fixed label under the key.
func keyRingID(derived []byte) string {
	mac := hmac.New(sha256.New, derived)
	mac.Write([]byte(keyRingIDLabel))
	return hex.EncodeToString(mac.Sum(nil)[:keyRingIDBytes])
}

// CurrentKeyID returns the public identifier of the current key.
func (r *KeyRing) CurrentKeyID() string {
	if r == nil || len(r.keys) == 0 {
		return ""
	}
	return r.keys[0].id
}

// CurrentPrefix returns the prefix every ciphertext under the current key starts with. It contains
// only lowercase letters, digits, and dots, so a store can select the rows that lack it.
func (r *KeyRing) CurrentPrefix() string {
	if r == nil || len(r.keys) == 0 {
		return ""
	}
	return keyRingHeader(r.keys[0].id) + keyRingSeparator
}

// Size returns the number of keys the ring holds, the current key included.
func (r *KeyRing) Size() int {
	if r == nil {
		return 0
	}
	return len(r.keys)
}

// EncryptString encrypts plaintext with the current key and a fresh random nonce.
func (r *KeyRing) EncryptString(plaintext string) (string, error) {
	if r == nil || len(r.keys) == 0 {
		return "", ErrInvalidKey
	}
	key := r.keys[0]
	nonce := make([]byte, key.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("crypto: failed to generate nonce: %w", err)
	}
	header := keyRingHeader(key.id)
	sealed := key.aead.Seal(nonce, nonce, []byte(plaintext), []byte(header))
	return header + keyRingSeparator + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptString decrypts a key ring ciphertext or a legacy ciphertext. A key ring ciphertext is
// opened only with the key it names. A legacy ciphertext names no key, so every key is tried, the
// current one first. It fails closed: ErrUnknownKey when the ciphertext names a key the ring does
// not hold, ErrInvalidCiphertext when the value is malformed, and ErrDecryptionFailed when no key
// authenticates it (a wrong key or a modified ciphertext).
func (r *KeyRing) DecryptString(ciphertext string) (string, error) {
	if r == nil || len(r.keys) == 0 {
		return "", ErrInvalidKey
	}
	keyID, body, versioned, err := parseKeyRingCiphertext(ciphertext)
	if err != nil {
		return "", err
	}
	var additional []byte
	if versioned {
		additional = []byte(keyRingHeader(keyID))
	}
	candidate := false
	for _, key := range r.keys {
		if versioned && key.id != keyID {
			continue
		}
		candidate = true
		if plaintext, ok := openKeyRingBody(key.aead, body, additional); ok {
			return plaintext, nil
		}
	}
	if !candidate {
		return "", ErrUnknownKey
	}
	return "", ErrDecryptionFailed
}

// IsCurrent reports whether ciphertext is in the key ring format under the current key. It reads
// only the header and does not authenticate the ciphertext.
func (r *KeyRing) IsCurrent(ciphertext string) bool {
	prefix := r.CurrentPrefix()
	return prefix != "" && strings.HasPrefix(ciphertext, prefix)
}

// ReencryptString returns ciphertext re-encrypted under the current key. When the ciphertext is
// already under the current key it is returned unchanged with changed=false, without decrypting.
func (r *KeyRing) ReencryptString(ciphertext string) (reencrypted string, changed bool, err error) {
	if r.IsCurrent(ciphertext) {
		return ciphertext, false, nil
	}
	plaintext, err := r.DecryptString(ciphertext)
	if err != nil {
		return "", false, err
	}
	reencrypted, err = r.EncryptString(plaintext)
	if err != nil {
		return "", false, err
	}
	return reencrypted, true, nil
}

// String describes the ring by public key identifiers only.
func (r *KeyRing) String() string {
	if r == nil || len(r.keys) == 0 {
		return "crypto.KeyRing{}"
	}
	return fmt.Sprintf("crypto.KeyRing{current:%s previous:%d}", r.keys[0].id, len(r.keys)-1)
}

// GoString keeps %#v from printing key material.
func (r *KeyRing) GoString() string { return r.String() }

// LogValue keeps structured logs from printing key material.
func (r *KeyRing) LogValue() slog.Value { return slog.StringValue(r.String()) }

func keyRingHeader(keyID string) string {
	return keyRingFormat + keyRingSeparator + keyID
}

func parseKeyRingCiphertext(ciphertext string) (keyID string, body []byte, versioned bool, err error) {
	encoded := ciphertext
	if rest, ok := strings.CutPrefix(ciphertext, keyRingFormat+keyRingSeparator); ok {
		versioned = true
		keyID, encoded, ok = strings.Cut(rest, keyRingSeparator)
		if !ok || !validKeyRingID(keyID) {
			return "", nil, false, ErrInvalidCiphertext
		}
	}
	body, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if decodeErr != nil || len(body) == 0 {
		return "", nil, false, ErrInvalidCiphertext
	}
	return keyID, body, versioned, nil
}

func validKeyRingID(keyID string) bool {
	if len(keyID) != 2*keyRingIDBytes {
		return false
	}
	for _, char := range keyID {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

func openKeyRingBody(aead cipher.AEAD, body, additional []byte) (string, bool) {
	nonceSize := aead.NonceSize()
	if len(body) < nonceSize+aead.Overhead() {
		return "", false
	}
	plaintext, err := aead.Open(nil, body[:nonceSize], body[nonceSize:], additional)
	if err != nil {
		return "", false
	}
	return string(plaintext), true
}
