package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const currentVersionPrefix = "v1:"

// Box provides symmetric AES-256-GCM encryption (with optional AAD scope binding and
// multi-key smooth rotation) and HMAC signing using the application master key.
type Box struct {
	primary  cipher.AEAD
	previous []cipher.AEAD
	key      []byte
	prevKeys [][]byte
}

// NewBox constructs a Box with a single 32-byte master key.
func NewBox(key []byte) (*Box, error) {
	return NewBoxWithPrevious(key, nil)
}

// NewBoxWithPrevious constructs a Box using primary for all new encryption/signing and
// optional previous 32-byte keys as read-only fallbacks during smooth key rotation.
func NewBoxWithPrevious(primary []byte, previous [][]byte) (*Box, error) {
	primaryAEAD, keyCopy, err := newGCM(primary)
	if err != nil {
		return nil, fmt.Errorf("primary key: %w", err)
	}
	prevAEADs := make([]cipher.AEAD, 0, len(previous))
	prevKeys := make([][]byte, 0, len(previous))
	for i, pk := range previous {
		aead, pkCopy, err := newGCM(pk)
		if err != nil {
			return nil, fmt.Errorf("previous key %d: %w", i, err)
		}
		prevAEADs = append(prevAEADs, aead)
		prevKeys = append(prevKeys, pkCopy)
	}
	return &Box{
		primary:  primaryAEAD,
		previous: prevAEADs,
		key:      keyCopy,
		prevKeys: prevKeys,
	}, nil
}

func newGCM(key []byte) (cipher.AEAD, []byte, error) {
	if len(key) != 32 {
		return nil, nil, fmt.Errorf("master key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("create aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("create gcm: %w", err)
	}
	keyCopy := make([]byte, len(key))
	copy(keyCopy, key)
	return aead, keyCopy, nil
}

// UserScope builds a canonical GCM AAD scope binding ciphertext to a specific user and namespace
// (e.g. "user:42:mijia") so ciphertexts cannot be replayed across users or modules.
func UserScope(userID int64, namespace string) string {
	return fmt.Sprintf("user:%d:%s", userID, strings.TrimSpace(namespace))
}

// Encrypt encrypts plaintext into a versioned base64url envelope without AAD binding.
func (b *Box) Encrypt(plaintext []byte) (string, error) {
	return b.EncryptScoped("", plaintext)
}

// Decrypt decodes and decrypts a versioned or legacy unprefixed ciphertext without AAD binding.
func (b *Box) Decrypt(encoded string) ([]byte, error) {
	return b.DecryptScoped("", encoded)
}

// EncryptScoped encrypts plaintext with AES-256-GCM binding scope as Additional Authenticated Data (AAD).
// The returned string uses the "v1:<base64url(nonce || ciphertext)>" envelope format.
func (b *Box) EncryptScoped(scope string, plaintext []byte) (string, error) {
	nonce := make([]byte, b.primary.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	var aad []byte
	if scope != "" {
		aad = []byte(scope)
	}
	sealed := b.primary.Seal(nonce, nonce, plaintext, aad)
	return currentVersionPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// DecryptScoped decodes and decrypts a ciphertext produced by EncryptScoped (or legacy Encrypt when scope == "").
// If decryption fails with the primary key, any configured previous keys are tried in order.
func (b *Box) DecryptScoped(scope, encoded string) ([]byte, error) {
	raw, err := decodeEnvelope(encoded)
	if err != nil {
		return nil, err
	}
	var aad []byte
	if scope != "" {
		aad = []byte(scope)
	}
	if plain, err := openGCM(b.primary, raw, aad); err == nil {
		return plain, nil
	}
	for _, fallback := range b.previous {
		if plain, err := openGCM(fallback, raw, aad); err == nil {
			return plain, nil
		}
	}
	return nil, errors.New("decrypt ciphertext failed")
}

// EncryptString encrypts a UTF-8 string under the given AAD scope.
func (b *Box) EncryptString(scope, plaintext string) (string, error) {
	return b.EncryptScoped(scope, []byte(plaintext))
}

// DecryptString decrypts a UTF-8 string encrypted under the given AAD scope.
func (b *Box) DecryptString(scope, encoded string) (string, error) {
	raw, err := b.DecryptScoped(scope, encoded)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// NeedsReencrypt reports whether encoded uses a legacy unversioned format or was encrypted
// with a previous key rather than the current primary key.
func (b *Box) NeedsReencrypt(scope, encoded string) bool {
	if !strings.HasPrefix(encoded, currentVersionPrefix) {
		return true
	}
	raw, err := decodeEnvelope(encoded)
	if err != nil {
		return false
	}
	var aad []byte
	if scope != "" {
		aad = []byte(scope)
	}
	_, err = openGCM(b.primary, raw, aad)
	return err != nil
}

// EncryptJSON marshals v to JSON and encrypts it under scope using box.
func EncryptJSON[T any](box *Box, scope string, v T) (string, error) {
	if box == nil {
		return "", errors.New("crypto box is nil")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal secret json: %w", err)
	}
	return box.EncryptScoped(scope, raw)
}

// DecryptJSON decrypts encoded under scope using box and unmarshals the JSON payload into T.
func DecryptJSON[T any](box *Box, scope, encoded string) (T, error) {
	var zero T
	if box == nil {
		return zero, errors.New("crypto box is nil")
	}
	raw, err := box.DecryptScoped(scope, encoded)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("unmarshal secret json: %w", err)
	}
	return out, nil
}

func decodeEnvelope(encoded string) ([]byte, error) {
	payload := encoded
	if strings.HasPrefix(encoded, currentVersionPrefix) {
		payload = strings.TrimPrefix(encoded, currentVersionPrefix)
	} else if idx := strings.IndexByte(encoded, ':'); idx > 0 {
		return nil, fmt.Errorf("unsupported ciphertext version %q", encoded[:idx])
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, fmt.Errorf("decode ciphertext: %w", err)
	}
	return raw, nil
}

func openGCM(aead cipher.AEAD, raw, aad []byte) ([]byte, error) {
	nonceSize := aead.NonceSize()
	if len(raw) < nonceSize {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ciphertext := raw[:nonceSize], raw[nonceSize:]
	return aead.Open(nil, nonce, ciphertext, aad)
}

// Sign computes a base64url HMAC-SHA256 signature using the primary master key.
func (b *Box) Sign(payload []byte) string {
	return hmacSign(b.key, payload)
}

// Verify checks payload against signature using the primary key, falling back to any
// configured previous keys so session signatures survive smooth key rotation.
func (b *Box) Verify(payload []byte, signature string) bool {
	if subtle.ConstantTimeCompare([]byte(hmacSign(b.key, payload)), []byte(signature)) == 1 {
		return true
	}
	for _, pk := range b.prevKeys {
		if subtle.ConstantTimeCompare([]byte(hmacSign(pk, payload)), []byte(signature)) == 1 {
			return true
		}
	}
	return false
}

func hmacSign(key, payload []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// MaskSecret returns a UI-safe masked representation of a secret string without leaking
// short secrets. Empty strings return empty; secrets <= 8 runes return "****".
func MaskSecret(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) <= 8 {
		return "****"
	}
	return string(runes[:4]) + "****" + string(runes[len(runes)-4:])
}

func SHA256Hex(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

func RandomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
