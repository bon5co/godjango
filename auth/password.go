package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

// derive is PBKDF2 with SHA-256, behind every hash made or checked here. Tests
// of this package replace it to count the iterations spent.
var derive = func(password string, salt []byte, iterations, length int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iterations, length)
}

const (
	passwordAlgorithm  = "pbkdf2_sha256"
	passwordIterations = 1_800_000
)

// PasswordCheck is the result of verifying an encoded password.
type PasswordCheck struct {
	OK          bool
	NeedsUpdate bool
}

// PasswordHasher stores and verifies Django-compatible encoded passwords.
type PasswordHasher struct{}

func NewPasswordHasher() *PasswordHasher {
	return &PasswordHasher{}
}

func (h *PasswordHasher) Encode(raw *string) (string, error) {
	if raw == nil {
		return "!" + rand.Text(), nil
	}

	salt := rand.Text()
	derived, err := derive(*raw, []byte(salt), passwordIterations, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("derive password hash: %w", err)
	}
	return fmt.Sprintf(
		"%s$%d$%s$%s",
		passwordAlgorithm,
		passwordIterations,
		salt,
		base64.StdEncoding.EncodeToString(derived),
	), nil
}

func (h *PasswordHasher) Check(raw *string, encoded string) (PasswordCheck, error) {
	if strings.HasPrefix(encoded, "!") {
		return PasswordCheck{}, nil
	}

	parts := strings.Split(encoded, "$")
	if len(parts) == 0 || parts[0] != passwordAlgorithm {
		return PasswordCheck{}, ErrUnknownPasswordAlgorithm
	}
	if len(parts) != 4 {
		return PasswordCheck{}, ErrInvalidPasswordEncoding
	}

	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations <= 0 {
		return PasswordCheck{}, ErrInvalidPasswordEncoding
	}
	expected, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil || len(expected) == 0 {
		return PasswordCheck{}, ErrInvalidPasswordEncoding
	}
	if raw == nil {
		return PasswordCheck{}, nil
	}

	derived, err := derive(*raw, []byte(parts[2]), iterations, len(expected))
	if err != nil {
		return PasswordCheck{}, fmt.Errorf("derive password hash: %w", err)
	}
	ok := subtle.ConstantTimeCompare(derived, expected) == 1
	return PasswordCheck{
		OK:          ok,
		NeedsUpdate: ok && iterations != passwordIterations,
	}, nil
}

// spendRest does the iterations by which checking a password against encoded, a
// hash that Check has read, falls short of the current strength. With the check
// that is the work of one hash, no more.
func (h *PasswordHasher) spendRest(password, encoded string) error {
	parts := strings.Split(encoded, "$")
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations >= passwordIterations {
		return err
	}
	_, err = derive(password, []byte(parts[2]), passwordIterations-iterations, sha256.Size)
	return err
}

func (h *PasswordHasher) IsUsable(encoded string) bool {
	return encoded != "" && !strings.HasPrefix(encoded, "!")
}
