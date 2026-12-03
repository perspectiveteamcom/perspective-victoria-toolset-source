package nginx

import (
	"math/big"
	"testing"
)

func TestRepeatedIncludeSelection(t *testing.T) {
	// Counts are computed on physical nodes without traversing every expansion.
	direct := &node{name: "fastcgi_pass"}
	current := &scope{parts: []part{{node: direct}}}
	for i := 0; i < 35; i++ {
		scope2 := &scope{parts: []part{{include: current}, {include: current}}}
		current = scope2
	}
	counts := current.occurrences()
	if counts[direct].Cmp(new(big.Int).Lsh(big.NewInt(1), 35)) != 0 {
		t.Fatal("wrong route count")
	}
	if err := selectionBudget(counts, false); err != nil {
		t.Fatal(err)
	}
	if err := selectionBudget(counts, true); err == nil {
		t.Fatal("unbounded release selection")
	}
	direct.name = "server"
	if err := selectionBudget(counts, false); err == nil {
		t.Fatal("unbounded server selection")
	}
}
