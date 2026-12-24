package env_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bon5co/godjango/env"
	"github.com/joho/godotenv"
)

// dataLoad loads the .env file holding content and returns what names got.
func dataLoad(t *testing.T, content string, names []string) (map[string]string, error) {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, ".env"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	values := make([]string, len(names))
	declarations := make([]env.Declaration, len(names))
	for i, name := range names {
		declarations[i] = env.Optional(name, &values[i], "<absent>")
	}
	err := env.New(declarations...).Load(env.WithEnvironment(nil), env.WithWorkingDirectory(directory))
	loaded := make(map[string]string)
	for i, name := range names {
		if values[i] != "<absent>" {
			loaded[name] = values[i]
		}
	}
	return loaded, err
}

func dataGodotenv(t *testing.T, content string) map[string]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	values, err := godotenv.Read(path)
	if err != nil {
		t.Fatalf("godotenv.Read(%q): %v", content, err)
	}
	return values
}

func TestDotEnvReadsEverythingElseAsBefore(t *testing.T) {
	for name, content := range map[string]string{
		"plain":                  "A=1\nB=two words\nC=\n",
		"no final newline":       "A=1\nB=2",
		"spaces":                 "  A = 1  \n\tB\t=\t2\t\n",
		"comments":               "# head\nA=1 # tail\nB=2#kept\n  # indented\nC=a # b # c\nD=#x\n",
		"export":                 "export A=1\nexport\tB=2\nexportC=3\n",
		"single quotes":          "A='x # y'\nB='a\\nb'\nC='it\\'s'\n",
		"double quotes":          "A=\"x # y\"\nB=\"a\\nb\\rc\"\nC=\"say \\\"hi\\\"\"\nD=\"a\\\\b\\tc\"\n",
		"text after a quote":     "A=\"x\" # note\nB='y' C=3\n",
		"multi-line":             "A=\"first\nsecond\n# not a comment\nB=not a key\"\nB='third\nfourth'\n",
		"CRLF":                   "A=1\r\nB=\"2\r\n3\"\r\n# c\r\nD='4'\r\nE=\r\n",
		"YAML style":             "A: 1\nB: \"two\"\nC:three\n",
		"unquoted with quotes":   "A=a\"b\"\nB=it's\nC=x=y:z\n",
		"non-ASCII":              "A=héllo wörld\nB=\"日本\"\nC=1\u00a0# tail\n",
		"backslashes":            "A=a\\b\nB=a\\\\b\nC=\"a\\qb\"\n",
		"repeated name":          "A=1\nA=2\n",
		"blank lines and spaces": "\n\n  \nA=1\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			want := dataGodotenv(t, content)
			names := slices.Collect(maps.Keys(want))
			got, err := dataLoad(t, content, names)
			if err != nil || !maps.Equal(got, want) {
				t.Errorf("Load(%q) = %q, %v; godotenv.Read gives %q", content, got, err, want)
			}
			// A dollar sign elsewhere in the file changes nothing about it.
			with := "DATA_DOLLAR=a$A\n" + content
			wantWith := maps.Clone(want)
			wantWith["DATA_DOLLAR"] = "a$A"
			got, err = dataLoad(t, with, append(names, "DATA_DOLLAR"))
			if err != nil || !maps.Equal(got, wantWith) {
				t.Errorf("Load(%q) = %q, %v; want %q", with, got, err, wantWith)
			}
		})
	}
}

func TestDotEnvDollarSignIsAnOrdinaryCharacter(t *testing.T) {
	for _, test := range []struct {
		content string
		want    map[string]string
	}{
		{"X=1\nA=$X\nB=\"$X\"\nC='$X'\n", map[string]string{"X": "1", "A": "$X", "B": "$X", "C": "$X"}},
		{"X=1\nA=${X}\nB=\"${X}\"\nC=$(X)\n", map[string]string{"X": "1", "A": "${X}", "B": "${X}", "C": "$(X)"}},
		{"A=$\nB=a$$b\nC=\"$$\"\n", map[string]string{"A": "$", "B": "a$$b", "C": "$$"}},
		{"A=k9$mQ2 # costs $5\n# $HOME\nB=$Z\n", map[string]string{"A": "k9$mQ2", "B": "$Z"}},
		{"export A=$X\nB: $Y\n", map[string]string{"A": "$X", "B": "$Y"}},
		{"A=\"$X\n$Y\"\nB=$Z\n", map[string]string{"A": "$X\n$Y", "B": "$Z"}},
		{"A=$X\r\nB=\"$Y\"\r\n", map[string]string{"A": "$X", "B": "$Y"}},
		{"A=\"a\\n$X\"\nB=a\\n$X\n", map[string]string{"A": "a\n$X", "B": "a\\n$X"}},
		{"A=$X", map[string]string{"A": "$X"}},
		{"A=\ue000$X\ue001\n", map[string]string{"A": "\ue000$X\ue001"}},
	} {
		names := slices.Collect(maps.Keys(test.want))
		got, err := dataLoad(t, test.content, names)
		if err != nil || !maps.Equal(got, test.want) {
			t.Errorf("Load(%q) = %q, %v; want %q", test.content, got, err, test.want)
		}
	}
}

// A backslash before a dollar sign is dropped unquoted and in double quotes,
// and kept in single quotes. Nothing is looked up for an escaped dollar sign,
// so the result is the one godotenv.Read gives.
func TestDotEnvBackslashBeforeADollarSign(t *testing.T) {
	var content string
	var names []string
	for backslashes := range 6 {
		run := "\\\\\\\\\\"[:backslashes]
		for _, form := range []struct{ name, quote string }{{"U", ""}, {"D", "\""}, {"S", "'"}} {
			name := form.name + string(rune('0'+backslashes))
			names = append(names, name)
			content += name + "=" + form.quote + "a" + run + "$X" + run + "b" + form.quote + "\n"
		}
	}
	got, err := dataLoad(t, content, names)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"U0": "a$Xb", "U1": "a$X\\b", "U2": "a\\$X\\\\b",
		"D0": "a$Xb", "D1": "a$Xb", "D3": "a\\$X\\b",
		"S0": "a$Xb", "S1": "a\\$X\\b",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q\n%s", name, got[name], want, content)
		}
	}
	// With an escaped dollar sign godotenv looks nothing up, so it says what
	// every other combination has to give.
	want := dataGodotenv(t, content)
	for _, name := range names {
		if name == "U0" || name == "D0" {
			continue
		}
		if got[name] != want[name] {
			t.Errorf("%s = %q, godotenv.Read gives %q", name, got[name], want[name])
		}
	}
}

func TestDotEnvWithADollarSignIsStillRefusedWhenItCannotBeRead(t *testing.T) {
	for _, content := range []string{"A$B=1\n", "A=\"$X\n", "B=$X\nnot a line\nC=1\n"} {
		if _, err := dataLoad(t, content, []string{"A"}); !errors.Is(err, env.ErrInvalidEnvironment) {
			t.Errorf("Load(%q) = %v, want ErrInvalidEnvironment", content, err)
		}
	}
	// The same file without the fault loads, dollar signs and all.
	got, err := dataLoad(t, "AB=$\nA=\"$X\"\n", []string{"A", "AB"})
	if err != nil || got["A"] != "$X" || got["AB"] != "$" {
		t.Errorf("Load = %q, %v", got, err)
	}
}
