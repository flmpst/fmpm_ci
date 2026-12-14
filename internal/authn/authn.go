// Package authn implements password hashing (Argon2id), opaque session
// tokens and runner API key generation.
package authn

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters. These follow RFC 9106 recommendations for
// interactive logins (64 MiB, 3 iterations, 4 lanes).
const (
	argonTime    = 3
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 4
	argonKeyLen  = 32
	saltLen      = 16
)

var (
	ErrMismatch      = errors.New("password mismatch")
	ErrInvalidHash   = errors.New("invalid password hash format")
	ErrPasswordShort = errors.New("password must be at least 8 characters")
	ErrPasswordLong  = errors.New("password must be at most 256 characters")
)

// HashPassword returns a PHC-formatted Argon2id hash:
// $argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>
func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", ErrPasswordShort
	}
	if len(password) > 256 {
		return "", ErrPasswordLong
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword checks password against a PHC Argon2id hash in constant
// time with respect to the derived key.
func VerifyPassword(password, encoded string) error {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" {
		return ErrInvalidHash
	}
	var memory uint32
	var timeCost uint32
	var threads uint8
	for _, p := range strings.Split(parts[3], ",") {
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			return ErrInvalidHash
		}
		v, err := strconv.Atoi(kv[1])
		if err != nil {
			return ErrInvalidHash
		}
		switch kv[0] {
		case "m":
			memory = uint32(v)
		case "t":
			timeCost = uint32(v)
		case "p":
			threads = uint8(v)
		}
	}
	if memory == 0 || timeCost == 0 || threads == 0 {
		return ErrInvalidHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return ErrInvalidHash
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return ErrInvalidHash
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrMismatch
	}
	return nil
}

// Token returns a URL-safe random token with n bytes of entropy.
func Token(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand failure is unrecoverable
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// SessionToken returns a new 32-byte session token.
func SessionToken() string { return Token(32) }

// RunnerAPIKey returns a long-term runner credential prefixed for
// identification ("frk_" = Forge runner key).
func RunnerAPIKey() string { return "frk_" + Token(32) }

// PairingToken returns a short-lived one-time pairing token.
func PairingToken() string { return "fpt_" + Token(24) }

// HashToken hashes opaque tokens for at-rest storage. Tokens have high
// entropy so a fast SHA-256 is appropriate (unlike passwords).
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ConstantTimeEqual compares two strings without leaking length by timing.
func ConstantTimeEqual(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

// ValidatePassword checks the password policy (length only; strength rules
// are intentionally minimal to avoid lock-outs).
func ValidatePassword(pw string) error {
	if len(pw) < 8 {
		return ErrPasswordShort
	}
	if len(pw) > 256 {
		return ErrPasswordLong
	}
	return nil
}
