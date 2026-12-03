package traceaudit

import (
	"sort"

	"github.com/dlclark/regexp2"
)

type difference struct {
	Missing []string `json:"missing_span_ids"`
	Extra   []string `json:"extra_span_ids"`
	Changed []string `json:"changed_parent_ids"`
}
type traceResult struct {
	Trace      string         `json:"trace_id"`
	Spans      int            `json:"spans"`
	Duplicates int            `json:"duplicates"`
	Missing    []string       `json:"missing_parent_ids"`
	Cross      []string       `json:"cross_trace_parent_spans"`
	Cycles     []string       `json:"cycle_span_ids"`
	Absent     []string       `json:"missing_expected_patterns"`
	Conflicts  []string       `json:"conflicting_span_ids"`
	Names      map[string]int `json:"names"`
	Comparison *difference    `json:"comparison,omitempty"`
	Passed     bool           `json:"passed"`
}
type report struct {
	Format   int           `json:"format"`
	ReadOnly bool          `json:"read_only"`
	Passed   bool          `json:"passed"`
	Traces   []traceResult `json:"traces"`
	Extra    []string      `json:"extra_comparison_trace_ids"`
	Meaning  string        `json:"meaning"`
}

func keys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type group struct {
	spans      map[string]span
	duplicates int
	conflicts  []string
}

func groupByTrace(spans []span) map[string]*group {
	groups := map[string]*group{}
	for _, s := range spans {
		g := groups[s.Trace]
		if g == nil {
			g = &group{spans: map[string]span{}, conflicts: []string{}}
			groups[s.Trace] = g
		}
		if prev, ok := g.spans[s.ID]; ok {
			g.duplicates++
			if prev != s {
				g.conflicts = append(g.conflicts, s.ID)
			}
		}
		g.spans[s.ID] = s
	}
	return groups
}

func cycleIDs(group map[string]span) []string {
	done := map[string]bool{}
	cycles := map[string]bool{}
	for sid := range group {
		positions := map[string]int{}
		trail := []string{}
		for current := sid; !done[current]; {
			s, ok := group[current]
			if !ok {
				break
			}
			if index, seen := positions[current]; seen {
				for _, id := range trail[index:] {
					cycles[id] = true
				}
				break
			}
			positions[current] = len(trail)
			trail = append(trail, current)
			current = s.Parent
		}
		for _, id := range trail {
			done[id] = true
		}
	}
	return keys(cycles)
}

func compare(first, second map[string]span) *difference {
	d := &difference{[]string{}, []string{}, []string{}}
	for _, id := range keys(first) {
		a := first[id]
		b, ok := second[id]
		if !ok {
			d.Missing = append(d.Missing, id)
		} else if a.Parent != b.Parent || a.ParentTrace != b.ParentTrace {
			d.Changed = append(d.Changed, id)
		}
	}
	for _, id := range keys(second) {
		if _, ok := first[id]; !ok {
			d.Extra = append(d.Extra, id)
		}
	}
	return d
}

func audit(input, against []span, external map[string]bool, patterns []*regexp2.Regexp) (report, error) {
	groups := groupByTrace(input)
	compared := groupByTrace(against)
	r := report{Format: 1, ReadOnly: true, Passed: true, Extra: []string{}, Meaning: "Structural/export checks only; uninstrumented PHP calls cannot be inferred from this result."}
	for _, tid := range keys(groups) {
		g := groups[tid]
		row := traceResult{Trace: tid, Spans: len(g.spans), Duplicates: g.duplicates, Names: map[string]int{}, Conflicts: g.conflicts, Cross: []string{}, Absent: []string{}, Cycles: cycleIDs(g.spans)}
		missing := map[string]bool{}
		for _, s := range g.spans {
			row.Names[s.Name]++
			if s.Parent == "" {
				continue
			}
			if s.ParentTrace != tid {
				row.Cross = append(row.Cross, s.ID)
			} else if _, ok := g.spans[s.Parent]; !ok && !external[s.Parent] {
				missing[s.Parent] = true
			}
		}
		row.Missing = keys(missing)
		sort.Strings(row.Cross)
		for _, pattern := range patterns {
			found := false
			for name := range row.Names {
				ok, err := pattern.MatchString(name)
				if err != nil {
					return report{}, err
				}
				if ok {
					found = true
					break
				}
			}
			if !found {
				row.Absent = append(row.Absent, pattern.String())
			}
		}
		row.Passed = len(row.Missing)+len(row.Cross)+len(row.Cycles)+len(row.Absent)+len(row.Conflicts) == 0
		if against != nil {
			var other map[string]span
			if peer := compared[tid]; peer != nil {
				other = peer.spans
			}
			d := compare(g.spans, other)
			row.Comparison = d
			row.Passed = row.Passed && len(d.Missing)+len(d.Extra)+len(d.Changed) == 0
		}
		r.Traces = append(r.Traces, row)
		r.Passed = r.Passed && row.Passed
	}
	for _, id := range keys(compared) {
		if groups[id] == nil {
			r.Extra = append(r.Extra, id)
			r.Passed = false
		}
	}
	return r, nil
}
