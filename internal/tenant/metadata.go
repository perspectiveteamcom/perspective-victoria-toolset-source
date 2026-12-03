package tenant

import (
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

func Profiles(args []string) error { return migrate(args, "profiles", profileRoutes) }
func Metadata(args []string) error { return migrate(args, "trace-metadata", metadataRoutes) }

func profileRoutes(_ object, routes []object) ([]object, error) {
	account := ""
	write := false
	for _, r := range routes {
		paths, err := stringsOf(r["src_paths"])
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			if strings.HasPrefix(path, "/profiles/") {
				return nil, nil
			}
		}
	}
	for _, r := range routes {
		paths, err := stringsOf(r["src_paths"])
		if err != nil {
			return nil, err
		}
		write = write || slices.Contains(paths, "/v1/logs")
		headers, err := stringsOf(r["headers"])
		if err != nil {
			return nil, err
		}
		for _, h := range headers {
			if v, ok := strings.CutPrefix(h, "AccountID:"); ok {
				v = strings.TrimSpace(v)
				if !digits.MatchString(v) || (account != "" && account != v) {
					return nil, errors.New("ambiguous profile account")
				}
				account = v
			}
		}
	}
	if account == "" {
		return nil, errors.New("missing profile account")
	}
	path := "/profiles/querier.v1.QuerierService/[A-Za-z]+"
	if write {
		path = "/profiles/ingest"
	}
	return append(routes, fixedRoute([]any{path}, "http://pyroscope:4040", "1", []any{"X-Scope-OrgID: " + account})), nil
}

var digits = regexp.MustCompile("^[0-9]+$")

func metadataRoutes(_ object, routes []object) ([]object, error) {
	const path = "/traces/select/jaeger/api/metadata/query"
	source, existing := -1, -1
	for i, r := range routes {
		paths, err := stringsOf(r["src_paths"])
		if err != nil {
			return nil, err
		}
		if slices.Contains(paths, "/traces/select/jaeger/.*") || slices.Contains(paths, "/traces/select/.*") {
			if source >= 0 {
				return nil, errors.New("ambiguous trace read route")
			}
			source = i
		}
	}
	if source < 0 {
		return nil, nil
	}
	for i, r := range routes {
		paths, _ := stringsOf(r["src_paths"])
		if slices.Contains(paths, path) {
			if existing >= 0 {
				return nil, errors.New("duplicate metadata routes")
			}
			existing = i
		}
	}
	src := routes[source]
	headers, err := stringsOf(src["headers"])
	if err != nil {
		return nil, err
	}
	accounts, projects := 0, 0
	for _, h := range headers {
		if strings.HasPrefix(h, "AccountID:") {
			accounts++
		}
		if strings.HasPrefix(h, "ProjectID:") {
			projects++
		}
	}
	if accounts != 1 || projects != 1 {
		return nil, errors.New("metadata requires fixed AccountID and ProjectID headers")
	}
	prefix, ok := src["url_prefix"].(string)
	if !ok {
		return nil, errors.New("missing trace URL prefix")
	}
	next := fixedRoute([]any{path}, strings.TrimRight(prefix, "/")+"/select/logsql", "5", src["headers"])
	if existing >= 0 {
		if existing > source || !reflect.DeepEqual(routes[existing], next) {
			return nil, errors.New("custom metadata route needs operator review")
		}
		return nil, nil
	}
	return slices.Insert(routes, source, next), nil
}
