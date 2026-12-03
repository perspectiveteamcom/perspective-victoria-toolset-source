package delivery

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadTransport(t *testing.T) {
	redirected := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-fixture" {
			t.Error("missing bearer credential")
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/credential-sink", 302)
		case "/credential-sink":
			redirected = true
		case "/large":
			io.WriteString(w, strings.Repeat("x", responseLimit+1))
		default:
			io.WriteString(w, "[]")
		}
	}))
	defer srv.Close()
	c, err := newClient(srv.URL, "private-fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/redirect", "/large", "/wrong-shape"} {
		var o object
		if err := c.get(path, nil, nil, &o); err == nil || strings.Contains(err.Error(), "private-fixture") {
			t.Fatalf("%s: %v", path, err)
		}
	}
	if redirected {
		t.Fatal("followed credential redirect")
	}
	for _, s := range []string{"http://remote.test", "https://name:password@host.test", "https://host.test/path", "https://host.test?token=private", "https://host.test/#fragment"} {
		if _, err := newClient(s, "fixture", false); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
}
