package hostconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
)

// LegacyDigest reproduces the JSON serialization used by pre-Go recovery receipts.
func LegacyDigest(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	var out strings.Builder
	quoted, escaped := false, false
	for _, r := range strings.TrimSpace(buf.String()) {
		if quoted && r >= 127 {
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&out, "\\u%04x", u)
			}
			continue
		}
		out.WriteRune(r)
		if escaped {
			escaped = false
			continue
		}
		if quoted && r == '\\' {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
		}
		if !quoted && (r == ',' || r == ':') {
			out.WriteByte(' ')
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(out.String()))), nil
}
