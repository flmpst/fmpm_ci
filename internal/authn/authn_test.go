package authn

import (
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$") {
		t.Errorf("unexpected hash format: %q", h)
	}
	if err := VerifyPassword("correct horse battery staple", h); err != nil {
		t.Errorf("verify good password: %v", err)
	}
	if err := VerifyPassword("wrong password", h); err != ErrMismatch {
		t.Errorf("verify bad password err = %v, want ErrMismatch", err)
	}
	// Different salts must produce different hashes.
	h2, _ := HashPassword("correct horse battery staple")
	if h == h2 {
		t.Error("hashes should differ due to random salt")
	}
}

func TestHashPasswordPolicy(t *testing.T) {
	if _, err := HashPassword("short"); err != ErrPasswordShort {
		t.Errorf("short password err = %v", err)
	}
	if _, err := HashPassword(strings.Repeat("x", 300)); err != ErrPasswordLong {
		t.Errorf("long password err = %v", err)
	}
	if err := ValidatePassword("12345678"); err != nil {
		t.Errorf("validate 8 chars: %v", err)
	}
}

func TestVerifyInvalidHash(t *testing.T) {
	for _, bad := range []string{
		"", "plaintext", "$argon2i$v=19$m=1,t=1,p=1$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=0,t=3,p=4$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=65536,t=3,p=4$!!!$aGFzaA",
	} {
		if err := VerifyPassword("x", bad); err == nil {
			t.Errorf("VerifyPassword(%q) accepted invalid hash", bad)
		}
	}
}

func TestTokens(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		tok := SessionToken()
		if len(tok) < 40 {
			t.Fatalf("token too short: %q", tok)
		}
		if seen[tok] {
			t.Fatal("duplicate token generated")
		}
		seen[tok] = true
	}
	if !strings.HasPrefix(RunnerAPIKey(), "frk_") {
		t.Error("runner key prefix missing")
	}
	if !strings.HasPrefix(PairingToken(), "fpt_") {
		t.Error("pairing token prefix missing")
	}
	if HashToken("abc") == HashToken("abd") {
		t.Error("hash collision")
	}
	if HashToken("abc") != HashToken("abc") {
		t.Error("hash not deterministic")
	}
	if !ConstantTimeEqual("abc", "abc") || ConstantTimeEqual("abc", "abd") {
		t.Error("constant time compare broken")
	}
}
