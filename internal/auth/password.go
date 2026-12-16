package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	// OWASP Password Storage Cheat Sheet recommended Argon2id parameters (64 MiB).
	argonMemory  uint32 = 64 * 1024
	argonTime    uint32 = 2
	argonThreads uint8  = 1
	argonSaltLen        = 16
	argonKeyLen  uint32 = 32

	// OWASP / NIST SP 800-63B password length policy (without MFA: >= 15 chars, max >= 64).
	MinPasswordLength = 15
	MaxPasswordBytes  = 128
)

var (
	ErrPasswordTooShort   = fmt.Errorf("password must be at least %d characters long (OWASP / NIST SP 800-63B)", MinPasswordLength)
	ErrPasswordTooLong    = fmt.Errorf("password must not exceed %d bytes", MaxPasswordBytes)
	ErrPasswordCommon     = errors.New("password is too common or breached; choose a unique passphrase")
	ErrInvalidHashFormat  = errors.New("invalid password hash format")
	dummyArgon2idHash     string
)

// Subset of widely breached / common passwords & patterns to reject per OWASP & NIST SP 800-63B.
var commonPasswordBlocklist = map[string]bool{
	"password":               true,
	"password123":            true,
	"password123456":         true,
	"password1234567":        true,
	"123456789012345":        true,
	"1234567890123456":       true,
	"qwertyuiopasdfg":        true,
	"qwertyuiop12345":        true,
	"administrator123":       true,
	"adminadminadmin":        true,
	"letmeinletmein1":        true,
	"welcome12345678":        true,
	"changeme1234567":        true,
	"vexpaasadmin123":        true,
	"000000000000000":        true,
	"111111111111111":        true,
	"aaaaaaaaaaaaaaa":        true,
	"correcthorsebatterystaple": true,
}

func init() {
	// Pre-compute a valid Argon2id dummy hash once so login for unknown users executes
	// identical Argon2id work (prevents timing-based username enumeration per OWASP).
	h, err := HashPassword("vexpaas-dummy-timing-equalizer-passphrase")
	if err == nil {
		dummyArgon2idHash = h
	}
}

// ValidatePassword enforces OWASP Authentication Cheat Sheet & NIST SP 800-63B rules:
// - Minimum 15 characters (password-only without MFA), maximum 128 bytes (no silent truncation)
// - Allows all printable, Unicode, and whitespace characters (no composition rules)
// - Blocks common/breached passwords and username repetition
func ValidatePassword(password, username string) error {
	if len(password) > MaxPasswordBytes {
		return ErrPasswordTooLong
	}
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return ErrPasswordTooShort
	}
	lower := strings.ToLower(strings.TrimSpace(password))
	if commonPasswordBlocklist[lower] {
		return ErrPasswordCommon
	}
	if username != "" {
		uLower := strings.ToLower(strings.TrimSpace(username))
		if uLower != "" && (lower == uLower || lower == uLower+uLower || lower == uLower+"1234567890") {
			return ErrPasswordCommon
		}
	}
	return nil
}

// HashPassword hashes a plaintext password with Argon2id and a CSPRNG salt in PHC string format.
func HashPassword(password string) (string, error) {
	if len(password) > MaxPasswordBytes {
		return "", ErrPasswordTooLong
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// VerifyPassword compares a candidate password against an Argon2id PHC hash in constant time.
func VerifyPassword(password, encodedHash string) bool {
	if len(password) == 0 || len(password) > MaxPasswordBytes {
		return false
	}
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var mem, timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &timeCost, &threads); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	computed := argon2.IDKey([]byte(password), salt, timeCost, mem, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(computed, expected) == 1
}

// VerifyDummy runs Argon2id against the pre-computed dummy hash to equalize response time
// when a login targets an unknown, disabled, or locked account.
func VerifyDummy(password string) {
	if dummyArgon2idHash != "" && len(password) <= MaxPasswordBytes {
		_ = VerifyPassword(password, dummyArgon2idHash)
	}
}

// GenerateRandomPassword creates a CSPRNG high-entropy bootstrap password.
func GenerateRandomPassword(length int) (string, error) {
	const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789-_@#"
	b := make([]byte, length)
	raw := make([]byte, length)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	for i := range raw {
		b[i] = alphabet[int(raw[i])%len(alphabet)]
	}
	return string(b), nil
}
