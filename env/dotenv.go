package env

import (
	"bytes"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/joho/godotenv"
)

// readDotEnv reads a .env file as godotenv does, except that a dollar sign is
// an ordinary character: no value is built from another one.
func readDotEnv(path string) (map[string]string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.ContainsRune(content, '$') {
		return godotenv.UnmarshalBytes(content)
	}

	// godotenv expands what it finds behind a dollar sign, so it reads the
	// file with a character the file does not have in its place.
	placeholder := rune(0xE000)
	for bytes.ContainsRune(content, placeholder) {
		placeholder++
	}
	values, err := godotenv.UnmarshalBytes(hideDollars(content, placeholder))
	if err != nil {
		return nil, err
	}
	for name, value := range values {
		values[name] = strings.ReplaceAll(value, string(placeholder), "$")
	}
	return values, nil
}

// hideDollars writes placeholder for every dollar sign of a value, and takes
// out the backslashes that godotenv would have removed together with the
// expansion. It finds the values the way godotenv does; what is not a value
// (names and comments) stays as it is.
func hideDollars(content []byte, placeholder rune) []byte {
	var out bytes.Buffer
	copied := 0
	rewrite := func(start, end int, quote byte) {
		out.Write(content[copied:start])
		copied = end
		backslashes := 0
		var value []byte
		for _, next := range content[start:end] {
			switch next {
			case '\\':
				backslashes++
			case '$':
				// Single quotes keep every backslash. Unquoted, one goes. In
				// double quotes godotenv removes escapes first, which leaves
				// one too many only after an even number of them.
				switch {
				case quote == 0 && backslashes > 0:
					value = value[:len(value)-1]
				case quote == '"' && backslashes > 0 && backslashes%2 == 0:
					value = value[:len(value)-2]
				}
				backslashes = 0
				value = utf8.AppendRune(value, placeholder)
				continue
			default:
				backslashes = 0
			}
			value = append(value, next)
		}
		out.Write(value)
	}

	position := 0
	for {
		position = skip(content, position, unicode.IsSpace)
		if position == len(content) {
			break
		}
		if content[position] == '#' {
			newline := bytes.IndexByte(content[position:], '\n')
			if newline < 0 {
				break
			}
			position += newline
			continue
		}
		if separator := bytes.IndexAny(content[position:], "=:"); separator >= 0 {
			position += separator + 1
		}
		position = skip(content, position, isBlank)
		if position == len(content) {
			break
		}

		if quote := content[position]; quote == '"' || quote == '\'' {
			end := closingQuote(content, position)
			if end < 0 {
				// godotenv refuses the file.
				break
			}
			rewrite(position+1, end, quote)
			position = end + 1
			continue
		}
		end := bytes.IndexAny(content[position:], "\r\n")
		if end < 0 {
			end = len(content) - position
		}
		rewrite(position, position+end, 0)
		position += end
	}
	out.Write(content[copied:])
	return out.Bytes()
}

func skip(content []byte, position int, skipped func(rune) bool) int {
	for position < len(content) {
		next, size := utf8.DecodeRune(content[position:])
		if !skipped(next) {
			break
		}
		position += size
	}
	return position
}

// isBlank is godotenv's space inside a line.
func isBlank(next rune) bool {
	switch next {
	case '\t', '\v', '\f', '\r', ' ', 0x85, 0xA0:
		return true
	}
	return false
}

// closingQuote returns where the quote opened at open ends: at the next quote
// of its kind that no backslash precedes.
func closingQuote(content []byte, open int) int {
	for position := open + 1; position < len(content); position++ {
		if content[position] == content[open] && content[position-1] != '\\' {
			return position
		}
	}
	return -1
}
