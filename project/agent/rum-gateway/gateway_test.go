package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserOriginAndPrivatePath(t *testing.T) {
	events := []string{}
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if strings.Contains(string(data), "secret-example") {
			t.Error("export contains private URL data")
		}
		events = append(events, r.URL.Path)
	}))
	defer collector.Close()
	g := gateway{[]string{"https://shop.invalid"}, collector.URL, "shop-browser", collector.Client(), make(chan struct{}, 1)}
	data := `{"version":2,"page":"home","path":"/hello?password=secret-example","view":"12345678123456781234567812345678","pageView":true,"metrics":[],"errors":[]}`
	post := func(origin, body string) int {
		r := httptest.NewRequest("POST", "/v1/browser", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w.Code
	}
	if s := post("https://other.invalid", data); s != 403 {
		t.Fatal(s)
	}
	if s := post(g.origins[0], data+"{}"); s != 400 {
		t.Fatal(s)
	}
	if len(events) != 0 {
		t.Fatal(events)
	}
	if s := post(g.origins[0], data); s != 202 {
		t.Fatal(s)
	}
	if len(events) == 0 {
		t.Fatal("accepted without export")
	}
}
