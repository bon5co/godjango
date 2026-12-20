package orgs

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestInvitationsNewTokenIs32RandomBytesInBase64URLWithoutPadding(t *testing.T) {
	seen := map[string]bool{}
	for index := 0; index < 500; index++ {
		token, err := invitationsNewToken()
		if err != nil {
			t.Fatal(err)
		}
		if len(token) != invitationsTokenLength || strings.ContainsAny(token, "=+/") {
			t.Fatalf("token %q: length %d or characters outside base64url", token, len(token))
		}
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(raw) != 32 {
			t.Fatalf("token %q decodes to %d bytes, err %v, want 32", token, len(raw), err)
		}
		if !invitationsTokenShape(token) {
			t.Fatalf("a token this package issued fails its own shape check: %q", token)
		}
		if seen[token] {
			t.Fatalf("token %q was issued twice", token)
		}
		seen[token] = true
	}
}

func TestInvitationsHashTokenIsHexSHA256(t *testing.T) {
	// The FIPS 180-2 test vector for "abc".
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := invitationsHashToken("abc"); got != want {
		t.Errorf("hash of abc = %s, want %s", got, want)
	}
	if invitationsHashToken("a") == invitationsHashToken("b") {
		t.Error("different tokens hash alike")
	}
}

func TestInvitationsTokenShape(t *testing.T) {
	valid := strings.Repeat("A", 43)
	for _, test := range []struct {
		name, token string
		want        bool
	}{
		{"43 base64url characters", valid, true},
		{"with dash and underscore", strings.Repeat("-_", 21) + "a", true},
		{"empty", "", false},
		{"42 characters", valid[:42], false},
		{"44 characters", valid + "A", false},
		{"padding", valid[:42] + "=", false},
		{"plus", valid[:42] + "+", false},
		{"slash", valid[:42] + "/", false},
		{"space", valid[:42] + " ", false},
		{"non-ASCII", valid[:41] + "é", false},
		{"newline", valid[:42] + "\n", false},
	} {
		if got := invitationsTokenShape(test.token); got != test.want {
			t.Errorf("%s: shape(%q) = %v, want %v", test.name, test.token, got, test.want)
		}
	}
}
