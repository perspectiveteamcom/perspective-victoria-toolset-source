package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var invalid = errors.New("invalid profile")

type project struct{ Service, Project, Environment string }

func validate(r io.Reader, labels project, now time.Time) (string, []byte, error) {
	var fields map[string]json.RawMessage
	dec := json.NewDecoder(r)
	if err := dec.Decode(&fields); err != nil || len(fields) != 5 {
		return "", nil, invalid
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return "", nil, invalid
	}
	var runtime, folded string
	var rate int
	var from, until float64
	for key, dest := range map[string]any{"runtime": &runtime, "folded": &folded, "sample_rate": &rate, "from": &from, "until": &until} {
		data := fields[key]
		if len(data) == 0 || string(data) == "null" || json.Unmarshal(data, dest) != nil {
			return "", nil, invalid
		}
	}
	if (runtime != "web" && runtime != "cli") || rate < 1 || rate > 100 || until < from {
		return "", nil, invalid
	}
	current := float64(now.UnixNano()) / 1e9
	if from < current-86400 || until > current+60 || folded == "" || strings.ContainsRune(folded, 0) {
		return "", nil, invalid
	}
	normalized := strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n", "\x1c", "\n", "\x1d", "\n", "\x1e", "\n").Replace(folded)
	lines := strings.Split(strings.TrimSuffix(normalized, "\n"), "\n")
	if len(lines) > 1000 {
		return "", nil, invalid
	}
	for _, line := range lines {
		i := strings.LastIndexByte(line, ' ')
		if i < 1 || utf8.RuneCountInString(line[:i]) > 32768 {
			return "", nil, invalid
		}
		count, err := strconv.ParseUint(line[i+1:], 10, 64)
		if err != nil || count < 1 || count > 10000000 {
			return "", nil, invalid
		}
	}
	name := "magento.cpu{service_name=" + labels.Service + ",project=" + labels.Project + ",environment=" + labels.Environment + ",runtime=" + runtime + "}"
	q := url.Values{"name": {name}, "from": {strconv.FormatInt(int64(from*1e6), 10)}, "until": {strconv.FormatInt(int64(until*1e6), 10)}, "sampleRate": {strconv.Itoa(rate)}, "spyName": {"excimer"}, "format": {"groups"}, "units": {"samples"}, "aggregationType": {"sum"}}
	return q.Encode(), []byte(folded), nil
}
