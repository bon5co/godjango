package orgs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// invitationsTokenBytes is the size of an invitation's random token.
const invitationsTokenBytes = 32

// invitationsTokenLength is the length of a token as text: 32 bytes in
// base64url without padding.
const invitationsTokenLength = 43

// invitationsNewToken returns a fresh bearer token: 32 bytes from crypto/rand,
// base64url without padding. Only invitationsHashToken of it is ever stored.
func invitationsNewToken() (string, error) {
	raw := make([]byte, invitationsTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("godjango orgs: generate invitation token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// invitationsHashToken is the hex SHA-256 of the token as it appears in the
// accept link. A lookup computes it and finds the row by that hash, so the
// raw token is never compared, stored or logged.
func invitationsHashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// invitationsTokenShape reports whether text could be a token this package
// issued: exactly 43 base64url characters. A request for anything else is
// answered like an unknown token without touching the database.
func invitationsTokenShape(text string) bool {
	if len(text) != invitationsTokenLength {
		return false
	}
	for index := 0; index < len(text); index++ {
		character := text[index]
		switch {
		case character >= 'A' && character <= 'Z',
			character >= 'a' && character <= 'z',
			character >= '0' && character <= '9',
			character == '-', character == '_':
		default:
			return false
		}
	}
	return true
}
