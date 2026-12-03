package traceaudit

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

type span struct{ Trace, ID, Parent, ParentTrace, Name string }

var hexDigits = regexp.MustCompile("^[0-9a-fA-F]+$")

func identifier(value string, size int) (string, error) {
	if value == "" {
		return "", nil
	}
	if len(value) <= 2*size && hexDigits.MatchString(value) {
		return strings.Repeat("0", 2*size-len(value)) + strings.ToLower(value), nil
	}
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(data) != size {
		return "", errors.New("invalid trace or span ID")
	}
	return hex.EncodeToString(data), nil
}

type rawSpan struct {
	TraceID       string
	SpanID        string
	ParentSpanID  string
	Name          *string
	OperationName string
	References    []struct{ RefType, SpanID, TraceID string }
}

func decodeSpan(data json.RawMessage) (span, error) {
	var raw rawSpan
	if err := json.Unmarshal(data, &raw); err != nil {
		return span{}, err
	}
	trace, err := identifier(raw.TraceID, 16)
	if err != nil {
		return span{}, err
	}
	id, err := identifier(raw.SpanID, 8)
	if err != nil {
		return span{}, err
	}
	if strings.Trim(trace, "0") == "" || strings.Trim(id, "0") == "" {
		return span{}, errors.New("missing/zero span or trace ID")
	}
	name := raw.OperationName
	if raw.Name != nil {
		name = *raw.Name
	}
	parentTrace := trace
	childOf := false
	for _, ref := range raw.References {
		if ref.RefType != "CHILD_OF" {
			continue
		}
		if childOf {
			return span{}, errors.New("multiple CHILD_OF references")
		}
		childOf = true
		raw.ParentSpanID = ref.SpanID
		if ref.TraceID != "" {
			parentTrace, err = identifier(ref.TraceID, 16)
			if err != nil {
				return span{}, err
			}
		}
	}
	parent, err := identifier(raw.ParentSpanID, 8)
	if err != nil {
		return span{}, err
	}
	if strings.Trim(parent, "0") == "" {
		parent = ""
	}
	return span{trace, id, parent, parentTrace, name}, nil
}

func visit(data json.RawMessage, out *[]span) error {
	switch data[0] {
	case '[':
		var entries []json.RawMessage
		if err := json.Unmarshal(data, &entries); err != nil {
			return err
		}
		for _, entry := range entries {
			if err := visit(entry, out); err != nil {
				return err
			}
		}
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(data, &obj); err != nil {
			return err
		}
		if obj["spanId"] != nil || obj["spanID"] != nil {
			s, err := decodeSpan(data)
			if err != nil {
				return err
			}
			*out = append(*out, s)
			return nil
		}
		for _, key := range []string{"data", "resourceSpans", "scopeSpans", "instrumentationLibrarySpans", "spans"} {
			if child := obj[key]; child != nil {
				if err := visit(child, out); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func load(path string) ([]span, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	var out []span
	for {
		var data json.RawMessage
		err := dec.Decode(&data)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := visit(data, &out); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no spans in input")
	}
	return out, nil
}
