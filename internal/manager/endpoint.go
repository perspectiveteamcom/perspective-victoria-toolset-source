package manager

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"victoria/internal/configfile"
	"victoria/internal/delivery"
)

func (m *manager) checkEndpoint(endpoint string) error {
	check := func(path, expected string) error {
		status, err := output(m.command("curl", "--silent", "--show-error", "--connect-timeout", "5", "--max-time", "10", "--output", "/dev/null", "--write-out", "%{http_code}", strings.TrimRight(endpoint, "/")+path))
		if err != nil {
			return err
		}
		if status != expected {
			return fmt.Errorf("%s: очікувався HTTP %s, отримано %s", path, expected, status)
		}
		return nil
	}
	if err := check("/v1/traces", "401"); err != nil {
		return err
	}
	if strings.HasPrefix(endpoint, "https://") {
		if err := check("/metrics", "404"); err != nil {
			return err
		}
	}
	fmt.Println("Endpoint відповідає очікувано з цієї машини. Доступ із сервера магазину перевіряють окремо.")
	return nil
}
func (m *manager) endpointSettings() error {
	option := m.menu("Спільний HTTPS-вхід центрального сервера", 1, "Задати URL наявного reverse proxy та перевірити його", "Підготувати HTTPS-конфіг Nginx для домену й наявних сертифікатів")
	if option == 0 {
		return nil
	}
	var endpoint string
	if option == 1 {
		endpoint = m.ask("HTTPS endpoint", read(filepath.Join(m.state, "endpoint")))
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return errors.New("потрібен HTTPS origin без пароля, параметрів чи шляху")
		}
		if port := u.Port(); port != "" {
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || n == 0 {
				return errors.New("invalid HTTPS port")
			}
		}
		if err = m.checkEndpoint(endpoint); err != nil {
			return err
		}
	} else {
		domain := m.ask("Домен телеметрії (DNS має вказувати на центральний сервер)", "")
		if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`).MatchString(domain) {
			return errors.New("потрібен DNS hostname без схеми та шляху")
		}
		cert := m.ask("Шлях fullchain PEM на центральному сервері", "/etc/letsencrypt/live/"+domain+"/fullchain.pem")
		key := m.ask("Шлях приватного ключа PEM", "/etc/letsencrypt/live/"+domain+"/privkey.pem")
		pathRE := regexp.MustCompile(`^/[a-zA-Z0-9_./-]+$`)
		if !pathRE.MatchString(cert) || !pathRE.MatchString(key) {
			return errors.New("потрібні абсолютні файлові шляхи")
		}
		data, err := os.ReadFile(filepath.Join(m.root, "central/nginx/nginx-telemetry.conf"))
		if err != nil {
			return err
		}
		text := strings.NewReplacer("/etc/letsencrypt/live/telemetry.example.com/fullchain.pem", cert, "/etc/letsencrypt/live/telemetry.example.com/privkey.pem", key, "telemetry.example.com", domain).Replace(string(data))
		path := filepath.Join(m.state, "nginx", domain+".conf")
		if err = configfile.Write(path, []byte(text), 0600); err != nil {
			return err
		}
		fmt.Printf("Підготовлено %s\n%s\n", path, text)
		if _, err = exec.LookPath("nginx"); err == nil && m.yes("Встановити цей файл у /etc/nginx/conf.d і перевірити Nginx?", false) {
			if err = m.installNginx(path); err != nil {
				return err
			}
		}
		endpoint = "https://" + domain
		if !m.yes("Зберегти цей URL як типовий для нових середовищ?", false) {
			return nil
		}
	}
	if err := m.save("endpoint", endpoint); err != nil {
		return err
	}
	fmt.Println("Типовий endpoint:", endpoint)
	return nil
}
func (m *manager) installNginx(path string) error {
	admin := func(args ...string) error {
		if os.Geteuid() != 0 {
			args = append([]string{"sudo"}, args...)
		}
		return run(m.command(args...))
	}
	const dest = "/etc/nginx/conf.d/observability.conf"
	backup := ""
	if exists(dest) {
		backup = filepath.Join(m.state, "nginx", "previous-"+strconv.FormatInt(time.Now().UnixNano(), 10)+".conf")
		if err := admin("cp", "-p", dest, backup); err != nil {
			return err
		}
	}
	if err := admin("install", "-m", "0644", path, dest); err != nil {
		return err
	}
	if err := admin("nginx", "-t"); err != nil {
		var restore error
		if backup != "" {
			restore = admin("cp", "-p", backup, dest)
		} else {
			restore = admin("rm", "-f", dest)
		}
		return errors.Join(err, restore)
	}
	if m.yes("Застосувати перевірений конфіг через nginx reload?", false) {
		return admin("nginx", "-s", "reload")
	}
	return nil
}
func (m *manager) delivery() error {
	path, _, err := m.bundle()
	if err != nil {
		return err
	}
	fmt.Println("Лише читання даних обраного tenant у центрі. Перед перевіркою відкрийте PHP-сторінки магазину, перевірте RUM зі згодою та створіть звичайну дію з новим application log.")
	backend := m.ask("Central read backend", "http://127.0.0.1:8427")
	minutes := m.ask("Перевірити останні хвилини (1–60)", "15")
	if m.done {
		return nil
	}
	return delivery.Run([]string{"--manifest", filepath.Join(path, "agent/deployment.json"), "--backend", backend, "--minutes", minutes})
}
