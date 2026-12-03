package tenant

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

//go:embed operations-users.json
var operations []byte

//go:embed tenant-users.json
var registered []byte

type route struct {
	Paths   []string `json:"src_paths"`
	Prefix  string   `json:"url_prefix"`
	Drop    int      `json:"drop_src_path_prefix_parts,omitempty"`
	Headers []string `json:"headers,omitempty"`
}
type user struct {
	Name   string  `json:"name,omitempty"`
	Token  string  `json:"bearer_token"`
	Routes []route `json:"url_map"`
}

func newUsers(slug, account, ingest, read string) ([]user, error) {
	template := registered
	if slug == "" {
		template = operations
	}
	var users []user
	if err := json.Unmarshal(template, &users); err != nil {
		return nil, err
	}
	for i := range users {
		u := &users[i]
		u.Name = strings.ReplaceAll(u.Name, "SLUG", slug)
		switch u.Token {
		case "INGEST_TOKEN":
			u.Token = ingest
		case "READ_TOKEN":
			u.Token = read
		default:
			return nil, errors.New("invalid credential placeholder")
		}
		for j := range u.Routes {
			r := &u.Routes[j]
			r.Prefix = strings.ReplaceAll(r.Prefix, "ACCOUNT", account)
			for k, h := range r.Headers {
				r.Headers[k] = strings.ReplaceAll(h, "ACCOUNT", account)
			}
		}
	}
	return users, nil
}

func addUsers(original []byte, account string, users []user) ([]byte, error) {
	// Raw messages preserve operator-specific fields and the precision of JSON numbers.
	var auth map[string]json.RawMessage
	if err := json.Unmarshal(original, &auth); err != nil {
		return nil, err
	}
	var existing []json.RawMessage
	if err := json.Unmarshal(auth["users"], &existing); err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, errors.New("expected an array of vmauth users")
	}
	pattern := regexp.MustCompile("/(insert|select)/" + regexp.QuoteMeta(account) + "(/|:|$)")
	for _, raw := range existing {
		var v struct {
			Routes []struct {
				Headers []string
				Prefix  json.RawMessage `json:"url_prefix"`
			} `json:"url_map"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		for _, r := range v.Routes {
			var prefixes []string
			if len(r.Prefix) > 0 {
				if r.Prefix[0] == '[' {
					if err := json.Unmarshal(r.Prefix, &prefixes); err != nil {
						return nil, err
					}
				} else {
					var prefix string
					if err := json.Unmarshal(r.Prefix, &prefix); err != nil {
						return nil, err
					}
					prefixes = []string{prefix}
				}
			}
			if slices.Contains(r.Headers, "AccountID: "+account) || slices.ContainsFunc(prefixes, pattern.MatchString) {
				return nil, fmt.Errorf("account %s is already used", account)
			}
		}
	}
	for _, u := range users {
		data, err := json.Marshal(u)
		if err != nil {
			return nil, err
		}
		existing = append(existing, data)
	}
	data, err := json.Marshal(existing)
	if err != nil {
		return nil, err
	}
	auth["users"] = data
	return jsonBytes(auth)
}
