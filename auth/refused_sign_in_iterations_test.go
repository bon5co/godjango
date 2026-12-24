package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

type sessUsers map[string]*User

func (users sessUsers) InsertUser(_ context.Context, user *User) error {
	users[user.Username] = user
	return nil
}

func (users sessUsers) UserByUsername(_ context.Context, name string) (*User, error) {
	if user, ok := users[name]; ok {
		return user, nil
	}
	return nil, ErrUserNotFound
}

// sessCountIterations replaces the key derivation by one that adds up the
// iterations asked for and does one of them.
func sessCountIterations(t *testing.T) *int {
	t.Helper()
	spent := new(int)
	real := derive
	derive = func(password string, salt []byte, iterations, length int) ([]byte, error) {
		*spent += iterations
		return pbkdf2.Key(sha256.New, password, salt, 1, length)
	}
	t.Cleanup(func() { derive = real })
	return spent
}

// sessHash is the hash of password with that many iterations, as the counting
// derivation reads it.
func sessHash(t *testing.T, password string, iterations int) string {
	t.Helper()
	key, err := derive(password, []byte("salt"), iterations, sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s$%d$salt$%s", passwordAlgorithm, iterations, base64.StdEncoding.EncodeToString(key))
}

func TestRefusedSignInsSpendTheIterationsOfOneHash(t *testing.T) {
	ctx := context.Background()
	spent := sessCountIterations(t)
	hasher := NewPasswordHasher()
	current := sessHash(t, "right", passwordIterations)
	older := sessHash(t, "right", 1000)
	almost := sessHash(t, "right", passwordIterations-1)
	stronger := sessHash(t, "right", passwordIterations+1000)

	logs := &strings.Builder{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	for name, test := range map[string]struct {
		hash       string
		inactive   bool
		password   string
		signsIn    bool
		unreadable bool
		iterations int
	}{
		"unknown name":                  {password: "right", iterations: passwordIterations},
		"no usable password":            {hash: "!random", password: "right", iterations: passwordIterations},
		"empty hash":                    {hash: "", password: "", iterations: passwordIterations},
		"another algorithm":             {hash: "argon2$argon2id$v=19$m=1,t=1,p=1$c2FsdA$aGFzaA", password: "right", unreadable: true, iterations: passwordIterations},
		"no separators":                 {hash: "plaintext-secret", password: "plaintext-secret", unreadable: true, iterations: passwordIterations},
		"too few parts":                 {hash: "pbkdf2_sha256$1000$salt", password: "right", unreadable: true, iterations: passwordIterations},
		"iterations that are no number": {hash: "pbkdf2_sha256$many$salt$aGFzaA==", password: "right", unreadable: true, iterations: passwordIterations},
		"no iterations":                 {hash: "pbkdf2_sha256$0$salt$aGFzaA==", password: "right", unreadable: true, iterations: passwordIterations},
		"a digest that is no base64":    {hash: "pbkdf2_sha256$1000$salt$***", password: "right", unreadable: true, iterations: passwordIterations},
		"wrong password":                {hash: current, password: "wrong", iterations: passwordIterations},
		"wrong password, older hash":    {hash: older, password: "wrong", iterations: passwordIterations},
		"wrong password, one short":     {hash: almost, password: "wrong", iterations: passwordIterations},
		"wrong password, stronger hash": {hash: stronger, password: "wrong", iterations: passwordIterations + 1000},
		"inactive":                      {hash: current, password: "right", inactive: true, iterations: passwordIterations},
		"inactive, older hash":          {hash: older, password: "right", inactive: true, iterations: passwordIterations},
		"right password":                {hash: current, password: "right", signsIn: true, iterations: passwordIterations},
		"right password, older hash":    {hash: older, password: "right", signsIn: true, iterations: 1000},
		"right password, stronger hash": {hash: stronger, password: "right", signsIn: true, iterations: passwordIterations + 1000},
	} {
		t.Run(name, func(t *testing.T) {
			users := sessUsers{}
			if name != "unknown name" {
				users["ann"] = &User{ID: "id-42", Username: "ann", PasswordHash: test.hash, IsActive: !test.inactive}
			}
			logs.Reset()
			*spent = 0
			user, err := NewManager(users, hasher).Authenticate(ctx, "ann", test.password)
			if err != nil || (user != nil) != test.signsIn {
				t.Fatalf("Authenticate = %v, %v, want signed in %v", user, err, test.signsIn)
			}
			if *spent != test.iterations {
				t.Errorf("iterations spent = %d, want %d", *spent, test.iterations)
			}
			logged := logs.String()
			if !test.unreadable {
				if logged != "" {
					t.Errorf("logged %q", logged)
				}
				return
			}
			if !strings.Contains(logged, "level=WARN") || !strings.Contains(logged, "user_id=id-42") {
				t.Errorf("log = %q, want a warning with the user id", logged)
			}
			for _, secret := range []string{"aGFzaA", "c2FsdA", "plaintext-secret", "salt$"} {
				if strings.Contains(logged, secret) {
					t.Errorf("the log holds %q of the hash: %q", secret, logged)
				}
			}
			if _, err := hasher.Check(&test.password, test.hash); err == nil {
				t.Error("Check of an unreadable hash returns no error")
			}
		})
	}
}
