package nginx

import (
	"errors"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

// Propagate counts through the include DAG. A shared physical node can serve
// many locations without requiring a copy of its subtree at each use.
func (s *scope) occurrences() map[*node]*big.Int {
	seen := map[*scope]bool{}
	var order []*scope
	var visit func(*scope)
	visit = func(s *scope) {
		if s == nil || seen[s] {
			return
		}
		seen[s] = true
		for _, p := range s.parts {
			if p.include != nil {
				visit(p.include)
			} else {
				visit(p.node.children)
			}
		}
		order = append(order, s)
	}
	visit(s)
	counts := map[*scope]*big.Int{s: big.NewInt(1)}
	nodes := map[*node]*big.Int{}
	for i := len(order) - 1; i >= 0; i-- {
		here := order[i]
		count := counts[here]
		for _, p := range here.parts {
			child := p.include
			if p.node != nil {
				if nodes[p.node] == nil {
					nodes[p.node] = new(big.Int)
				}
				nodes[p.node].Add(nodes[p.node], count)
				child = p.node.children
			}
			if child != nil {
				if counts[child] == nil {
					counts[child] = new(big.Int)
				}
				counts[child].Add(counts[child], count)
			}
		}
	}
	return nodes
}

type location struct {
	source     string
	start, end int
}

func (n *node) position(i int) location { return location{n.source, n.args[i].start, n.args[i].end} }

type route struct {
	node  *node
	owned bool
	count *big.Int
}
type routing struct {
	all       map[*node]*big.Int
	servers   []*node
	uses      []route
	upstreams map[string]*node
}

func (t *tree) routing(host string) (*routing, error) {
	http := t.root.selectNodes("http")
	if len(http) != 1 || http[0].children == nil {
		return nil, errors.New("expected exactly one Nginx http block")
	}
	r := &routing{all: t.root.occurrences(), upstreams: map[string]*node{}}
	for _, n := range http[0].children.selectNodes("upstream", "server") {
		if n.children == nil {
			continue
		}
		if n.name == "upstream" {
			if len(n.args) == 1 {
				name := n.args[0].value
				if r.upstreams[name] != nil {
					return nil, errors.New("duplicate Nginx upstream")
				}
				r.upstreams[name] = n
			}
			continue
		}
		owned := hasDirective(n.children, "server_name", host)
		if owned {
			r.servers = append(r.servers, n)
		}
		for child, count := range n.children.occurrences() {
			if !strings.HasSuffix(child.name, "_pass") {
				continue
			}
			if len(child.args) != 1 || child.children != nil {
				return nil, errors.New("unsupported Nginx proxy/backend directive")
			}
			r.uses = append(r.uses, route{child, owned, count})
		}
	}
	return r, nil
}

var scheme = regexp.MustCompile("^[a-z]+://")

func (r routing) backend(n *node, old, next string) (*node, error) {
	address := n.args[0].value
	if strings.ContainsAny(address, "$\\") {
		return nil, errors.New("variable FastCGI routes need an explicit deployment integration")
	}
	if address == old || address == next {
		for _, other := range r.uses {
			if !other.owned && other.node.position(0) == n.position(0) {
				return nil, errors.New("FastCGI snippet is shared with another virtual host")
			}
		}
		return n, nil
	}
	upstream := r.upstreams[address]
	if upstream == nil {
		return nil, errors.New("shop FastCGI route does not match the selected source FPM pool")
	}
	members := upstream.children.selectNodes("server")
	if len(members) != 1 || len(members[0].args) == 0 || (members[0].args[0].value != old && members[0].args[0].value != next) {
		return nil, errors.New("selected FastCGI upstream is not a single endpoint of the shop pool")
	}
	for _, other := range r.uses {
		host, _, _ := strings.Cut(scheme.ReplaceAllString(other.node.args[0].value, ""), "/")
		if strings.Contains(host, "$") {
			return nil, errors.New("variable backend prevents proving exclusive ownership of the FastCGI upstream")
		}
		if host == address && (!other.owned || other.node.name != "fastcgi_pass") {
			return nil, errors.New("FastCGI upstream is shared with another route")
		}
	}
	if r.all[members[0]].Cmp(big.NewInt(1)) != 0 {
		return nil, errors.New("FastCGI upstream member snippet is shared with another context")
	}
	return members[0], nil
}
func private(address string) bool {
	v, ok := strings.CutPrefix(address, "127.0.0.1:")
	if !ok || !regexp.MustCompile("^[0-9]{4,5}$").MatchString(v) {
		return false
	}
	port, err := strconv.Atoi(v)
	return err == nil && port >= 1024 && port <= 65535
}
func (t *tree) fastcgi(c hostconfig.Settings, old, next string, release map[string]string) (*plan, error) {
	addr := old
	if strings.HasPrefix(old, "/") {
		addr = "unix:" + old
	} else if !private(old) {
		return nil, errors.New("invalid old FPM listener")
	}
	if !private(next) {
		return nil, errors.New("an isolated FPM listener must be 127.0.0.1 with an unprivileged port")
	}
	r, err := t.routing(c["hostname"])
	if err != nil {
		return nil, err
	}
	edits := map[location]string{}
	total := new(big.Int)
	for _, u := range r.uses {
		if !u.owned || u.node.name != "fastcgi_pass" {
			continue
		}
		target, err := r.backend(u.node, addr, next)
		if err != nil {
			return nil, err
		}
		total.Add(total, u.count)
		if target.args[0].value != next {
			edits[target.position(0)] = next
		}
	}
	if total.Sign() == 0 {
		return nil, errors.New("no FastCGI route found for " + c["hostname"])
	}
	if !total.IsInt64() {
		return nil, errors.New("too many FastCGI routes")
	}
	if release != nil {
		if err := r.bindRelease(t.aliases, release, edits); err != nil {
			return nil, err
		}
	}
	positions := map[string][]location{}
	for loc := range edits {
		positions[loc.source] = append(positions[loc.source], loc)
	}
	changed := map[string]edit{}
	for name, locations := range positions {
		sort.Slice(locations, func(i, j int) bool { return locations[i].start > locations[j].start })
		s := t.files[name]
		for _, loc := range locations {
			s = s[:loc.start] + edits[loc] + s[loc.end:]
		}
		changed[name] = edit{s, len(locations)}
	}
	if err = t.addRUM(c, changed); err != nil {
		return nil, err
	}
	p := t.plan(changed, c["hostname"])
	p.Routes = total.Int64()
	p.SourceListener = old
	p.Listener = next
	return p, nil
}
