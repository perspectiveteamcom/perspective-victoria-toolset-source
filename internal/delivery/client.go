package delivery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type object = map[string]any

const responseLimit = 8 << 20

var shape = errors.New("Неочікувана структура відповіді backend.")

type client struct {
	endpoint, token string
	http            *http.Client
}

func newClient(endpoint, token string, allowHTTP bool) (client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || strings.IndexFunc(endpoint, func(r rune) bool { return r <= 32 }) >= 0 || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "https" && u.Scheme != "http") {
		return client{}, errors.New("invalid backend origin")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return client{}, errors.New("invalid backend port")
		}
	}
	if u.Scheme == "http" && !allowHTTP && !net.ParseIP(u.Hostname()).IsLoopback() {
		return client{}, errors.New("remote backend requires HTTPS")
	}
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return r <= 32 }) >= 0 {
		return client{}, errors.New("invalid read token")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	httpClient := &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return client{strings.TrimRight(endpoint, "/"), token, httpClient}, nil
}
func (c client) request(path string, query url.Values, body any) ([]byte, error) {
	address := c.endpoint + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	method := "GET"
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		method = "POST"
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, address, reader)
	if err != nil {
		return nil, errors.New("invalid backend request")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("Backend недоступний або TLS/timeout; перевірте адресу центрального vmauth.")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Backend HTTP %d; перевірте vmauth route і доступ читання.", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil {
		return nil, errors.New("помилка читання відповіді backend")
	}
	if len(data) > responseLimit {
		return nil, errors.New("Відповідь завелика; звузьте час перевірки.")
	}
	return data, nil
}
func (c client) get(path string, q url.Values, body any, out any) error {
	data, err := c.request(path, q, body)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) || json.Unmarshal(data, out) != nil {
		return shape
	}
	return nil
}
func (c client) logs(query string) ([]object, error) {
	data, err := c.request("/logs/select/logsql/query", url.Values{"query": {query}}, nil)
	if err != nil {
		return nil, err
	}
	var rows []object
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var row object
		if json.Unmarshal(line, &row) != nil || row == nil {
			return nil, shape
		}
		rows = append(rows, row)
	}
	return rows, nil
}

type vectorRow struct {
	Metric map[string]string
	Value  []any
}

func (c client) metrics(expr string, now int64) ([]vectorRow, error) {
	var result struct {
		Status string
		Data   struct {
			ResultType string
			Result     []vectorRow
		}
	}
	if err := c.get("/metrics/api/v1/query", url.Values{"query": {expr}, "time": {strconv.FormatInt(now, 10)}, "nocache": {"1"}}, nil, &result); err != nil {
		return nil, err
	}
	if result.Status != "success" || result.Data.ResultType != "vector" || result.Data.Result == nil {
		return nil, errors.New("Metrics API не повернув успішний instant vector.")
	}
	for _, row := range result.Data.Result {
		if row.Metric == nil || len(row.Value) != 2 {
			return nil, shape
		}
	}
	return result.Data.Result, nil
}
