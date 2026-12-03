package tenant

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRouteRegistrationPreservesOtherTenants(t *testing.T) {
	existing := []byte(`{"users":[],"operator_metadata":{"number":1234567890123456789}}`)
	for _, account := range []string{"11", "110"} {
		users, err := newUsers("shop-"+account, account, "write-"+account, "read-"+account)
		if err != nil {
			t.Fatal(err)
		}
		existing, err = addUsers(existing, account, users)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = addUsers(existing, account, users); err == nil {
			t.Fatal("accepted duplicate account")
		}
	}
	var cfg struct{ Users []user }
	if err := json.Unmarshal(existing, &cfg); err != nil || len(cfg.Users) != 4 {
		t.Fatal("registration lost users", err)
	}
	if !bytes.Contains(existing, []byte("1234567890123456789")) {
		t.Fatal("lost operator metadata")
	}
	for _, u := range cfg.Users {
		if len(u.Routes) == 0 || u.Token == "" {
			t.Fatal("empty tenant credential or routes")
		}
	}
}
