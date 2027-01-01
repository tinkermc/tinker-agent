package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

const (
	argonMemory  = 64 * 1024
	argonTime    = 3
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

var (
	dummyOnce sync.Once
	dummyHash string
)

func encodeArgon2(hash, salt []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	)
}

func deriveArgon2(password string, salt []byte, memory, time uint32, threads uint8, keyLen uint32) []byte {
	return argon2.IDKey([]byte(password), salt, time, memory, threads, keyLen)
}

// HashPassword creates an argon2id password hash with a fresh random salt.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := deriveArgon2(password, salt, argonMemory, argonTime, argonThreads, argonKeyLen)
	return encodeArgon2(hash, salt), nil
}

// VerifyPassword checks a password against an encoded argon2id hash. It
// returns nil on a match and an error otherwise.
func VerifyPassword(encoded, password string) error {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return ErrInvalidCredentials
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return ErrInvalidCredentials
	}
	var memory, time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return ErrInvalidCredentials
	}
	// Bound parameters so a corrupted file can't trigger enormous allocations.
	if memory == 0 || memory > 1024*1024 || time == 0 || time > 10 || threads == 0 || threads > 16 {
		return ErrInvalidCredentials
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return ErrInvalidCredentials
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return ErrInvalidCredentials
	}
	got := deriveArgon2(password, salt, memory, time, threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrInvalidCredentials
	}
	return nil
}

// verifyDummy burns comparable time when a username doesn't exist.
func verifyDummy(password string) {
	dummyOnce.Do(func() {
		salt := []byte("tinker-agent-dummy-salt")
		hash := deriveArgon2("tinker-agent-dummy-password", salt, argonMemory, argonTime, argonThreads, argonKeyLen)
		dummyHash = encodeArgon2(hash, salt)
	})
	_ = VerifyPassword(dummyHash, password)
}

// ValidatePassword enforces basic password length limits.
func ValidatePassword(password string) error {
	if len(password) < 8 {
		return ErrPasswordTooShort
	}
	if len(password) > 1024 {
		return ErrPasswordTooLong
	}
	return nil
}

// ParseExpirySeconds validates the configured session lifetime.
func ParseExpirySeconds(raw string) (int64, error) {
	seconds, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, ErrInvalidExpiry
	}
	return validateExpiry(seconds)
}

func validateExpiry(seconds int64) (int64, error) {
	const maxExpiry = int64(10 * 365 * 24 * 60 * 60)
	if seconds < 0 || seconds > maxExpiry {
		return 0, ErrInvalidExpiry
	}
	return seconds, nil
}
