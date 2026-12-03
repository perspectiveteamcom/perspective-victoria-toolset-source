package tenant

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var validSlug = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")

func Register(args []string) error {
	flags := flag.NewFlagSet("tenant-auth", flag.ContinueOnError)
	account := flags.Uint64("account", 0, "unique tenant account ID (2–4294967295)")
	var slug string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		slug = args[0]
		args = args[1:]
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if slug == "" && flags.NArg() == 1 {
		slug = flags.Arg(0)
	} else if flags.NArg() != 0 {
		return errors.New("expected one project slug")
	}
	if !validSlug.MatchString(slug) || *account < 2 || *account > 4294967295 {
		return errors.New("use a lowercase slug of 2–48 characters and account ID 2–4294967295")
	}
	return locked(func(root string) error { return register(root, slug, *account) })
}
func register(root, slug string, account uint64) error {
	directory := filepath.Join(root, "secrets")
	registry := filepath.Join(directory, "tenants")
	if err := os.MkdirAll(registry, 0700); err != nil {
		return err
	}
	destination := filepath.Join(registry, slug+".json")
	if _, err := os.Lstat(destination); err == nil {
		return errors.New("tenant already exists; refusing to rotate credentials implicitly")
	} else if !os.IsNotExist(err) {
		return err
	}
	path := filepath.Join(directory, "auth.yml")
	before, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	ingest, err := token()
	if err != nil {
		return err
	}
	read, err := token()
	if err != nil {
		return err
	}
	id := strconv.FormatUint(account, 10)
	users, err := newUsers(slug, id, ingest, read)
	if err != nil {
		return err
	}
	after, err := addUsers(before, id, users)
	if err != nil {
		return err
	}
	record, err := jsonBytes(map[string]any{"slug": slug, "account": account, "project_id": 0, "ingest_token": ingest, "read_token": read})
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return err
	}
	if err = create(destination, record); err != nil {
		return err
	}
	if err = saveAuth(path, "", before, after); err != nil {
		return errors.Join(err, os.Remove(destination))
	}
	fmt.Println("Tenant registered:", slug, "account", account)
	fmt.Println("Private credentials:", destination)
	fmt.Println("Reload with: docker compose exec -T vmauth /bin/sh -c 'kill -HUP 1'")
	return nil
}
