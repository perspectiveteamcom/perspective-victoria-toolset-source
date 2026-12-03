package delivery

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"victoria/internal/checkout"
)

type ExitStatus int

func (e ExitStatus) Error() string {
	return "delivery check " + strconv.Itoa(int(e))
}
func (e ExitStatus) ExitCode() int { return int(e) }
func invalidInput(message string) error {
	fmt.Fprintln(os.Stderr, message)
	return ExitStatus(2)
}
func Run(args []string) error {
	f := flag.NewFlagSet("check-project", flag.ContinueOnError)
	path := f.String("manifest", "", "agent/deployment.json")
	backend := f.String("backend", "http://127.0.0.1:8427", "private central vmauth origin")
	minutes := f.Int("minutes", 15, "window in minutes (1–60)")
	allow := f.Bool("allow-http", false, "allow private HTTP backend")
	asJSON := f.Bool("json", false, "print JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *minutes < 1 || *minutes > 60 || *path == "" || f.NArg() != 0 {
		return invalidInput("invalid arguments: provide --manifest FILE and --minutes 1..60")
	}
	m, err := readManifest(*path)
	if err != nil {
		return invalidInput("invalid deployment manifest")
	}
	root, err := checkout.Root()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(root, "secrets/tenants", m.Project+".json"))
	if err != nil {
		return invalidInput("cannot read project tenant credentials")
	}
	var tenant struct {
		Token string `json:"read_token"`
	}
	if json.Unmarshal(data, &tenant) != nil {
		return invalidInput("invalid project tenant credentials")
	}
	client, err := newClient(*backend, tenant.Token, *allow)
	if err != nil {
		return invalidInput("invalid backend origin or read credential")
	}
	defer client.http.CloseIdleConnections()
	c := newChecker(m, client, *minutes)
	r, checks, state := c.report()
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err = enc.Encode(r); err != nil {
			return err
		}
	} else {
		fmt.Printf("Проєкт %s: %s — %s\n", m.Project, r["start"], r["end"])
		labels := map[string]string{"observed": "Є ДАНІ", "missing": "НЕ ПІДТВЕРДЖЕНО", "error": "ПОМИЛКА ЗАПИТУ", "skipped": "НЕ ОБРАНО"}
		for _, item := range checks {
			fmt.Println(item.Signal+":", labels[item.Status])
			if item.Details != nil {
				data, _ := json.Marshal(item.Details)
				fmt.Println(" ", string(data))
			}
			if item.Status != "observed" {
				fmt.Println(" ", item.Hint)
			}
		}
		fmt.Println(r["limitation"])
	}
	switch state {
	case "error":
		return ExitStatus(2)
	case "incomplete":
		return ExitStatus(1)
	}
	return nil
}
