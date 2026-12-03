package nginx

import (
	"errors"
	"math/big"
)

// Ignore access rules and other directives the planner does not enumerate.
// Route ownership itself uses exact DAG counts, including very large counts.
func selectionBudget(counts map[*node]*big.Int, release bool) error {
	remaining := int64(200000)
	for n, count := range counts {
		selected := false
		switch n.name {
		case "http", "server", "upstream", "server_name", "listen", "pid", "auth_request", "limit_req_zone", "location":
			selected = true
		case "set", "root", "alias", "fastcgi_param", "fastcgi_pass":
			selected = release
		}
		if !selected && !(release && n.children != nil) {
			continue
		}
		if !count.IsInt64() || count.Int64() > remaining {
			return errors.New("Nginx directives selected for planning exceed the limit")
		}
		remaining -= count.Int64()
	}
	return nil
}
