package traceaudit

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strings"

	"github.com/dlclark/regexp2"
)

// Run returns 0 for intact traces, 2 for a completed audit with findings,
// and 1 when the export cannot be audited.
func Run(args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("trace-audit", flag.ContinueOnError)
	var external = map[string]bool{}
	var patterns []*regexp2.Regexp
	against := f.String("against", "", "downstream export of the same traces")
	f.Func("external-parent", "known parent span ID outside the capture (repeatable)", func(s string) error {
		id, err := identifier(s, 8)
		if err == nil {
			external[id] = true
		}
		return err
	})
	f.Func("expect", "operation pattern required in every trace (repeatable)", func(s string) error {
		pattern, err := regexp2.Compile(s, regexp2.RE2)
		if err == nil {
			patterns = append(patterns, pattern)
		}
		return err
	})
	// Operators commonly pass flags after the input path.
	positional := []string{}
	for len(args) > 0 {
		if err := f.Parse(args); err != nil {
			return 1, err
		}
		args = f.Args()
		if len(args) == 0 {
			break
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		return 1, errors.New("usage: trace-audit INPUT [--against FILE] [--expect PATTERN] [--external-parent ID]")
	}
	spans, err := load(positional[0])
	if err != nil {
		return 1, err
	}
	var comparison []span
	if *against != "" {
		comparison, err = load(*against)
		if err != nil {
			return 1, err
		}
	}
	r, err := audit(spans, comparison, external, patterns)
	if err != nil {
		return 1, err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return 1, err
	}
	if !r.Passed {
		return 2, nil
	}
	return 0, nil
}
