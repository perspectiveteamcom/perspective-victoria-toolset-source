package nginx

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type token struct {
	value, raw string
	start, end int
}
type node struct {
	name, source     string
	args             []token
	children         *scope
	opening, closing int
}
type part struct {
	node    *node
	include *scope
}
type scope struct{ parts []part }

var lexer = regexp.MustCompile(`^(?:\s+|#[^\n]*|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|(?:\\.|\$\{[^}\n]+\}|[^\s{};'"#])+|[{};])`)

func parse(text, source string) (*scope, error) {
	var tokens []token
	for offset := 0; offset < len(text); {
		ix := lexer.FindStringIndex(text[offset:])
		if ix == nil {
			return nil, fmt.Errorf("unsupported Nginx token in %s at %d", source, offset)
		}
		raw := text[offset : offset+ix[1]]
		start := offset
		offset += len(raw)
		if strings.TrimSpace(raw) == "" || raw[0] == '#' {
			continue
		}
		value := raw
		if raw[0] == '"' || raw[0] == '\'' {
			value = raw[1 : len(raw)-1]
		}
		tokens = append(tokens, token{value, raw, start, offset})
		if len(tokens) > 200000 {
			return nil, errors.New("Nginx configuration exceeds the planning limit")
		}
	}
	pos := 0
	var block func(int) (*scope, int, error)
	block = func(depth int) (*scope, int, error) {
		if depth > 64 {
			return nil, 0, errors.New("Nginx nesting exceeds the planning limit")
		}
		s := &scope{}
		for pos < len(tokens) {
			if tokens[pos].raw == "}" {
				if depth == 0 {
					return nil, 0, errors.New("unexpected Nginx closing brace")
				}
				pos++
				return s, tokens[pos-1].start, nil
			}
			first := pos
			for pos < len(tokens) && tokens[pos].raw != "}" && tokens[pos].raw != "{" && tokens[pos].raw != ";" {
				pos++
			}
			if first == pos || pos >= len(tokens) || tokens[pos].raw == "}" {
				return nil, 0, errors.New("incomplete Nginx directive")
			}
			delim := tokens[pos]
			n := &node{name: tokens[first].value, source: source, args: tokens[first+1 : pos], opening: delim.start}
			pos++
			if delim.raw == "{" {
				var err error
				n.children, n.closing, err = block(depth + 1)
				if err != nil {
					return nil, 0, err
				}
			}
			s.parts = append(s.parts, part{node: n})
		}
		if depth != 0 {
			return nil, 0, errors.New("unclosed Nginx block")
		}
		return s, 0, nil
	}
	root, _, err := block(0)
	return root, err
}
func (n *node) has(value string) bool {
	for _, a := range n.args {
		if a.value == value {
			return true
		}
	}
	return false
}
func (s *scope) selectNodes(names ...string) []*node {
	// Memoize filtered includes so unrelated repeated snippets remain constant cost.
	cache := map[*scope][]*node{}
	var selectScope func(*scope) []*node
	selectScope = func(s *scope) []*node {
		if s == nil {
			return nil
		}
		if v, ok := cache[s]; ok {
			return v
		}
		var out []*node
		for _, p := range s.parts {
			if p.include != nil {
				out = append(out, selectScope(p.include)...)
				continue
			}
			for _, name := range names {
				if p.node.name == name || (name == "{" && p.node.children != nil) {
					out = append(out, p.node)
					break
				}
			}
		}
		cache[s] = out
		return out
	}
	return selectScope(s)
}
