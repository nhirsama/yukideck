package crypto

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestBoxEncryptDecrypt(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	box, err := NewBox(key)
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}

	plain := []byte(`{"bot_token":"123456:ABC-secret","chat_id":"98765"}`)
	c1, err := box.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt 1: %v", err)
	}
	if !strings.HasPrefix(c1, "v1:") {
		t.Fatalf("expected v1: envelope prefix, got %q", c1)
	}
	c2, err := box.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt 2: %v", err)
	}
	if c1 == c2 {
		t.Fatalf("expected distinct nonces to produce different ciphertexts")
	}

	got, err := box.Decrypt(c1)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("plaintext mismatch: got %q want %q", got, plain)
	}

	// Tampering payload inside the v1 envelope must fail authentication.
	payload := strings.TrimPrefix(c1, "v1:")
	flipped := "A" + payload[1:]
	if flipped == payload {
		flipped = "B" + payload[1:]
	}
	if _, err := box.Decrypt("v1:" + flipped); err == nil {
		t.Fatalf("expected error decrypting tampered ciphertext")
	}

	// Unknown version prefix must fail.
	if _, err := box.Decrypt("v99:" + payload); err == nil {
		t.Fatalf("expected error for unsupported version prefix")
	}
}

func TestBoxLegacyUnprefixedCompatibility(t *testing.T) {
	key := bytes.Repeat([]byte{0x31}, 32)
	box, err := NewBox(key)
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}

	// Simulate pre-v1 ciphertext stored in existing DB rows (raw base64url without "v1:").
	nonce := bytes.Repeat([]byte{0x07}, box.primary.NonceSize())
	plain := []byte("legacy-secret-value")
	sealed := box.primary.Seal(nonce, nonce, plain, nil)
	legacy := base64.RawURLEncoding.EncodeToString(sealed)

	got, err := box.Decrypt(legacy)
	if err != nil {
		t.Fatalf("Decrypt legacy: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("legacy mismatch: got %q want %q", got, plain)
	}
	if !box.NeedsReencrypt("", legacy) {
		t.Fatalf("expected legacy unprefixed ciphertext to report NeedsReencrypt=true")
	}
}

func TestBoxScopedJSONAndReplayProtection(t *testing.T) {
	type cred struct {
		PassToken string `json:"pass_token"`
		UserID    string `json:"user_id"`
	}
	box, err := NewBox(bytes.Repeat([]byte{0x55}, 32))
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}

	scopeA := UserScope(101, "mijia")
	scopeB := UserScope(202, "mijia")
	scopeOtherMod := UserScope(101, "storage")

	in := cred{PassToken: "pt_secret", UserID: "998877"}
	enc, err := EncryptJSON(box, scopeA, in)
	if err != nil {
		t.Fatalf("EncryptJSON: %v", err)
	}

	got, err := DecryptJSON[cred](box, scopeA, enc)
	if err != nil {
		t.Fatalf("DecryptJSON same scope: %v", err)
	}
	if got != in {
		t.Fatalf("mismatch: got %+v want %+v", got, in)
	}

	// Replaying ciphertext across users, modules, or unscoped Decrypt must fail.
	if _, err := DecryptJSON[cred](box, scopeB, enc); err == nil {
		t.Fatalf("expected cross-user AAD replay to fail")
	}
	if _, err := DecryptJSON[cred](box, scopeOtherMod, enc); err == nil {
		t.Fatalf("expected cross-module AAD replay to fail")
	}
	if _, err := box.Decrypt(enc); err == nil {
		t.Fatalf("expected unscoped decrypt of scoped ciphertext to fail")
	}
}

func TestBoxKeyRotationFallback(t *testing.T) {
	oldKey := bytes.Repeat([]byte{0x11}, 32)
	newKey := bytes.Repeat([]byte{0x99}, 32)

	oldBox, err := NewBox(oldKey)
	if err != nil {
		t.Fatalf("oldBox: %v", err)
	}
	scope := UserScope(7, "mijia")
	oldEnc, err := oldBox.EncryptString(scope, "rotated-secret")
	if err != nil {
		t.Fatalf("old EncryptString: %v", err)
	}
	oldSig := oldBox.Sign([]byte("session-cookie"))

	rotatedBox, err := NewBoxWithPrevious(newKey, [][]byte{oldKey})
	if err != nil {
		t.Fatalf("NewBoxWithPrevious: %v", err)
	}

	got, err := rotatedBox.DecryptString(scope, oldEnc)
	if err != nil {
		t.Fatalf("DecryptString with previous key fallback: %v", err)
	}
	if got != "rotated-secret" {
		t.Fatalf("got %q want %q", got, "rotated-secret")
	}
	if !rotatedBox.NeedsReencrypt(scope, oldEnc) {
		t.Fatalf("expected old-key ciphertext to report NeedsReencrypt=true")
	}
	if !rotatedBox.Verify([]byte("session-cookie"), oldSig) {
		t.Fatalf("expected HMAC verify to accept previous key signature")
	}

	freshEnc, err := rotatedBox.EncryptString(scope, "rotated-secret")
	if err != nil {
		t.Fatalf("fresh EncryptString: %v", err)
	}
	if rotatedBox.NeedsReencrypt(scope, freshEnc) {
		t.Fatalf("expected primary-key v1 ciphertext to report NeedsReencrypt=false")
	}
}

func TestBoxSignVerify(t *testing.T) {
	key := bytes.Repeat([]byte{0x24}, 32)
	box, err := NewBox(key)
	if err != nil {
		t.Fatalf("NewBox: %v", err)
	}
	payload := []byte("session-payload")
	sig := box.Sign(payload)
	if !box.Verify(payload, sig) {
		t.Fatalf("expected signature verification to pass")
	}
	if box.Verify([]byte("other-payload"), sig) {
		t.Fatalf("expected signature verification to fail on modified payload")
	}
}

func TestMaskSecret(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"12345678", "****"},
		{"123456789", "1234****6789"},
		{"123456:ABC-secret-XYZ", "1234****-XYZ"},
		{"中文密钥测试12345", "中文密钥****2345"},
	}
	for _, tc := range cases {
		if got := MaskSecret(tc.in); got != tc.want {
			t.Errorf("MaskSecret(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
