package firebirddialect

import (
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/uptrace/bun/dialect"
)

var errStringNul = errors.New("firebirddialect: string contains a NUL byte (0x00)")

// appendText is s as a string literal, as a BLOB SUB_TYPE TEXT concatenation of literals past
// maxTextChars. The BLOB converts back to VARCHAR on a VARCHAR column that fits it.
func appendText(b []byte, s string) []byte {
	if strings.IndexByte(s, 0) >= 0 {
		return dialect.AppendError(b, errStringNul)
	}
	if len(s) <= maxTextChars || utf8.RuneCountInString(s) <= maxTextChars {
		return appendQuoted(b, s)
	}
	chunk, s := cutChars(s, maxTextChars)
	b = append(b, "(CAST("...)
	b = appendQuoted(b, chunk)
	b = append(b, " AS BLOB SUB_TYPE TEXT)"...)
	for len(s) > 0 {
		chunk, s = cutChars(s, maxTextChars)
		b = append(b, " || "...)
		b = appendQuoted(b, chunk)
	}
	return append(b, ')')
}

// cutChars splits s after its first n characters.
func cutChars(s string, n int) (string, string) {
	for i := range s {
		if n == 0 {
			return s[:i], s[i:]
		}
		n--
	}
	return s, ""
}

// appendQuoted is s in single quotes, each quote doubled: Firebird literals have no other escapes.
func appendQuoted(b []byte, s string) []byte {
	b = append(b, '\'')
	for {
		i := strings.IndexByte(s, '\'')
		if i < 0 {
			break
		}
		b = append(b, s[:i+1]...)
		b = append(b, '\'')
		s = s[i+1:]
	}
	b = append(b, s...)
	return append(b, '\'')
}

func appendHex(b, bs []byte) []byte {
	b = append(b, "X'"...)
	b = hex.AppendEncode(b, bs)
	return append(b, '\'')
}
