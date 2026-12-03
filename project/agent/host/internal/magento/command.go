package magento

import (
	"errors"
	"fmt"
	"io"
	"os"

	"victoria/observability-agent/internal/hostconfig"
)

func Run(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("provide a Magento operation and its input")
	}
	action, args := args[0], args[1:]
	switch action {
	case "cron-retention-summary", "browser-config-summary":
		if len(args) > 2 || len(args) == 2 && args[1] != "--applied" {
			return errors.New("provide plan file and optional --applied")
		}
		if action == "cron-retention-summary" {
			return retentionSummary(args[0], len(args) == 2, out)
		}
		return browserSummary(args[0], len(args) == 2, out)
	case "package-check":
		return checkPackages(args)
	case "otel-package-requirement", "otel-pdo-requirement":
		c, err := readContract(args[0])
		if err != nil {
			return err
		}
		name, version := c.Name, c.Constraint
		if action == "otel-pdo-requirement" {
			if err = c.checkPDO(); err != nil {
				return err
			}
			name, version = c.PDO.Name, c.PDO.Version
		}
		_, err = fmt.Fprintf(out, "%s:%s\n", name, version)
		return err
	case "cron", "cron-pause":
		if len(args) != 3 {
			return errors.New("provide crontab, settings and output")
		}
		b, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		c, err := hostconfig.Load(args[1])
		if err != nil {
			return err
		}
		s, n := Cron(string(b), c, action == "cron-pause")
		if err = hostconfig.Write(args[2], []byte(s), 0600); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, n)
		return err
	}
	return errors.New("unknown Magento operation")
}
