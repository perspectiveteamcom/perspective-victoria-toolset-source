package traceaudit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dlclark/regexp2"
)

func TestStructuralChecks(t *testing.T) {
	root := span{"trace", "a", "", "trace", "GET catalog"}
	child := span{"trace", "b", "a", "trace", "PDO.query"}
	good := []span{root, child}
	changed := child
	changed.Parent = "b"
	external := root
	external.Parent = "f"
	cross := child
	cross.ParentTrace = "other"
	extra := span{"another", "a", "", "another", "POST"}
	for _, tc := range []struct {
		name         string
		input, other []span
		pattern      string
		pass         bool
	}{
		{"transport", good, good, `(?<=PDO\.)query`, true},
		{"missing operation", good, nil, "Redis", false},
		{"dangling parent", []span{child}, nil, "", false},
		{"self cycle", []span{changed}, nil, "", false},
		{"known external", []span{external}, nil, "", true},
		{"cross trace", []span{root, cross}, nil, "", false},
		{"lost span", good, []span{root}, "", false},
		{"changed parent", good, []span{root, changed}, "", false},
		{"additional trace", good, []span{root, child, extra}, "", false},
		{"retry", []span{root, child, child}, nil, "", true},
		{"conflicting retry", []span{root, child, changed}, nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := regexp2.MustCompile(tc.pattern, regexp2.RE2)
			r, err := audit(tc.input, tc.other, map[string]bool{"f": true}, []*regexp2.Regexp{p})
			if err != nil || r.Passed != tc.pass {
				t.Fatalf("report %+v, error %v", r, err)
			}
		})
	}
}
func TestPairedExports(t *testing.T) {
	dir := t.TempDir()
	raw := filepath.Join(dir, "spans.jsonl")
	stored := filepath.Join(dir, "jaeger.json")
	doc := `{"resourceSpans":[{"scopeSpans":[{"spans":[{"spanId":"AQEBAQEBAQE=","traceId":"ab","name":"root"}]}]}]}
{"traceId":"ab","spanId":"2","parentSpanId":"AQEBAQEBAQE=","name":"child"}`
	jaeger := `{"data":[{"spans":[{"spanID":"0101010101010101","traceID":"ab","operationName":"root"},{"spanID":"2","traceID":"ab","operationName":"child","references":[{"refType":"CHILD_OF","spanID":"0101010101010101"}]}]}]}`
	for path, content := range map[string]string{raw: doc, stored: jaeger} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	first, err := load(raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := load(stored)
	if err != nil {
		t.Fatal(err)
	}
	r, err := audit(first, second, nil, nil)
	if err != nil || !r.Passed || r.Traces[0].Spans != 2 {
		t.Fatalf("report %+v, error %v", r, err)
	}
}
