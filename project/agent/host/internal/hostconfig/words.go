package hostconfig

import (
	"errors"
	"regexp"
	"strings"
)

// Words interprets POSIX quoting without shell expansion or execution.
func Words(input string) ([]string, error) {
	var words []string
	var word strings.Builder
	var quote byte
	started := false
	for i := 0; i < len(input); i++ {
		ch := input[i]
		if quote == 0 && strings.ContainsRune(" \t\r\n", rune(ch)) {
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
			continue
		}
		started = true
		if ch == '\'' || ch == '"' {
			if ch == quote {
				quote = 0
				continue
			}
			if quote == 0 {
				quote = ch
				continue
			}
		}
		if ch == '\\' && quote != '\'' {
			i++
			if i == len(input) {
				return nil, errors.New("unterminated escape")
			}
			if quote == '"' && input[i] != '"' && input[i] != '\\' {
				word.WriteByte('\\')
			}
			ch = input[i]
		}
		word.WriteByte(ch)
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	if started {
		words = append(words, word.String())
	}
	return words, nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

func Quote(word string) string {
	if plainWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", "'\"'\"'") + "'"
}
