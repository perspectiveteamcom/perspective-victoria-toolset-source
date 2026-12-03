package manager

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"victoria/internal/configfile"
	"victoria/internal/nativepkg"
	"victoria/internal/tenant"
)

func (m *manager) binaries() error {
	path := m.fields["binaries"]
	if path == "" || (m.fields["runtime"] != "native" && m.fields["runtime"] != "hypernode") {
		return nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(m.profile), path)
	}
	if exists(path) {
		if !exists(filepath.Join(path, "manifest.json")) || !exists(filepath.Join(path, "SHA256SUMS")) {
			return fmt.Errorf("неповний каталог %s", path)
		}
		cmd := m.command("sha256sum", "-c", "SHA256SUMS")
		cmd.Dir = path
		if err := run(cmd); err != nil {
			return err
		}
		fmt.Println("Використано готові бінарники:", path)
		return nil
	}
	match := regexp.MustCompile("^linux-(amd64|arm64)-").FindStringSubmatch(filepath.Base(path))
	if match == nil {
		return errors.New("власний каталог бінарників має вже існувати")
	}
	return nativepkg.Build(m.root, path, match[1], m.has("infrastructure"), true)
}
func (m *manager) ensureTenant() error {
	dir := filepath.Join(m.root, "secrets")
	if !exists(filepath.Join(dir, "auth.yml")) {
		return errors.New("центр ще не ініціалізовано")
	}
	if exists(filepath.Join(dir, "tenants", m.slug+".json")) {
		fmt.Printf("Доступи %s вже існують і будуть використані повторно.\n", m.slug)
		return nil
	}
	id, err := nextAccount(dir)
	if err != nil {
		return err
	}
	value := m.ask("ID облікового запису сховища (запропоновано вільний)", strconv.Itoa(id))
	if m.done {
		return io.EOF
	}
	if err = tenant.Register([]string{m.slug, "--account", value}); err != nil {
		return err
	}
	c, err := m.prepareCompose()
	if err == nil {
		if id, err := output(c.cmd("ps", "-q", "--status", "running", "vmauth")); err == nil && id != "" {
			return c.reloadAuth()
		}
	}
	fmt.Println("Доступи збережено. vmauth прочитає їх під час запуску центру.")
	return nil
}
func nextAccount(dir string) (int, error) {
	used := map[int]bool{1: true}
	files, err := filepath.Glob(filepath.Join(dir, "tenants", "*.json"))
	if err != nil {
		return 0, err
	}
	for _, path := range files {
		data, err := configfile.Read(path)
		if err != nil {
			return 0, err
		}
		id, err := strconv.Atoi(fmt.Sprint(data["account"]))
		if err != nil {
			return 0, err
		}
		used[id] = true
	}
	auth, err := configfile.Read(filepath.Join(dir, "auth.yml"))
	if err != nil {
		return 0, err
	}
	re := regexp.MustCompile(`/(insert|select)/([0-9]+)(/|:|$)`)
	users, _ := auth["users"].([]any)
	for _, u := range users {
		user, _ := u.(configfile.Object)
		routes, _ := user["url_map"].([]any)
		for _, v := range routes {
			route, _ := v.(configfile.Object)
			headers, _ := route["headers"].([]any)
			for _, h := range headers {
				if s, ok := strings.CutPrefix(fmt.Sprint(h), "AccountID: "); ok {
					id, err := strconv.Atoi(s)
					if err != nil {
						return 0, err
					}
					used[id] = true
				}
			}
			for _, m := range re.FindAllStringSubmatch(fmt.Sprint(route["url_prefix"]), -1) {
				id, err := strconv.Atoi(m[2])
				if err != nil {
					return 0, err
				}
				used[id] = true
			}
		}
	}
	id := 101
	for used[id] {
		id++
	}
	return id, nil
}
func (m *manager) generate() error {
	if err := m.load(m.profile); err != nil {
		return err
	}
	if err := m.render(m.profile, "", true); err != nil {
		return err
	}
	if err := m.binaries(); err != nil {
		return err
	}
	if err := m.ensureTenant(); err != nil {
		return err
	}
	dest := filepath.Join(m.root, "projects", m.slug)
	if exists(dest) {
		prefix := dest + "-" + time.Now().UTC().Format("20060102T150405")
		dest = prefix
		for i := 1; exists(dest); i++ {
			dest = fmt.Sprintf("%s-%d", prefix, i)
		}
	}
	if err := m.render(m.profile, dest, false); err != nil {
		return err
	}
	if err := m.save(m.slug+".bundle", dest); err != nil {
		return err
	}
	fmt.Println("Комплект готовий:", dest)
	fmt.Println("Наступні дії в меню середовища: підключити Grafana та створити архів для магазину.")
	return nil
}
func (m *manager) bundle() (string, configfile.Object, error) {
	path := read(filepath.Join(m.state, m.slug+".bundle"))
	if path == "" {
		path = filepath.Join(m.root, "projects", m.slug)
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	rel, err := filepath.Rel(filepath.Join(m.root, "projects"), path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil, errors.New("комплект має бути в projects/ цієї інсталяції")
	}
	data, err := configfile.Read(filepath.Join(path, "agent/deployment.json"))
	if err != nil {
		return "", nil, err
	}
	if data["project"] != m.slug {
		return "", nil, errors.New("спочатку згенеруйте комплект для цього середовища")
	}
	return path, data, nil
}
func (m *manager) export() error {
	path, d, err := m.bundle()
	if err != nil {
		return err
	}
	switch d["bundle_format"] {
	case "agent-only-v1", "agent-only-v2", "agent-only-v3":
	default:
		return errors.New("комплект має попередній формат. Спочатку підготуйте новий комплект")
	}
	if err := verifyBundle(m.root, filepath.Join(path, "agent"), d); err != nil {
		return fmt.Errorf("regenerate the bundle before export: %w", err)
	}
	dir := filepath.Join(m.root, "exports")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, "."+m.slug+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	name := strings.TrimPrefix(filepath.Base(stage), ".") + ".tar.gz"
	archive := filepath.Join(stage, name)
	if err = run(m.command("tar", "-czf", archive, "-C", path, "agent")); err != nil {
		return err
	}
	if err = run(m.command("gzip", "-t", archive)); err != nil {
		return err
	}
	cmd := m.command("tar", "-tzf", archive)
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		return err
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Chmod(archive, 0600); err != nil {
		return err
	}
	sum := archive + ".sha256"
	if err = os.WriteFile(sum, []byte(fmt.Sprintf("%x  %s\n", hash.Sum(nil), name)), 0600); err != nil {
		return err
	}
	dest := filepath.Join(dir, name)
	if err = os.Link(sum, dest+".sha256"); err != nil {
		return err
	}
	if err = os.Link(archive, dest); err != nil {
		return errors.Join(err, os.Remove(dest+".sha256"))
	}
	fmt.Printf("Архів для магазину: %s\nКонтрольна сума: %s.sha256\nРозмір: %d байтів. Передайте обидва файли через SSH/SFTP.\nНа сервері магазину перед розпакуванням: sha256sum -c %s.sha256\n", dest, dest, size, name)
	return nil
}
