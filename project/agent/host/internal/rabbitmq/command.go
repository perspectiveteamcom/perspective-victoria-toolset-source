package rabbitmq

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"victoria/observability-agent/internal/hostconfig"
)

var arity = map[string][2]int{
	"rabbitmq-prepare": {2, 2}, "rabbitmq-plan-check": {2, 3}, "rabbitmq-ready": {2, 3},
	"rabbitmq-restore-check": {2, 2}, "rabbitmq-receipt-path": {1, 1}, "rabbitmq-journal-begin": {3, 3},
	"rabbitmq-journal-step": {3, 3}, "rabbitmq-install-file": {3, 3}, "rabbitmq-install-receipt": {2, 2},
	"rabbitmq-recovery-plan": {3, 3}, "rabbitmq-recovery-restore": {1, 1}, "rabbitmq-recovery-finish": {1, 1}, "rabbitmq-plan-files": {1, 1},
}

func Run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("provide a RabbitMQ operation")
	}
	action, args := args[0], args[1:]
	a, ok := arity[action]
	if !ok || len(args) < a[0] || len(args) > a[1] {
		return errors.New("invalid arguments for " + action)
	}
	switch action {
	case "rabbitmq-plan-files":
		p, err := load(filepath.Join(args[0], "plan.json"))
		if err != nil {
			return err
		}
		for i, f := range p.Files {
			if _, err = fmt.Fprintf(out, "%d\x00%s\x00", i, f.Path); err != nil {
				return err
			}
		}
		return nil
	case "rabbitmq-install-file":
		return installFile(args[0], args[1], args[2])
	case "rabbitmq-install-receipt":
		return installReceipt(args[0], args[1])
	case "rabbitmq-journal-step":
		return step(args[0], args[1], args[2])
	case "rabbitmq-recovery-restore":
		return restore(args[0])
	case "rabbitmq-recovery-finish":
		return finish(args[0])
	case "rabbitmq-recovery-plan":
		s, err := recoverPlan(args[0], args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, s)
		return err
	}
	c, err := hostconfig.Load(args[0])
	if err != nil {
		return err
	}
	switch action {
	case "rabbitmq-journal-begin":
		return begin(c, args[1], args[2])
	case "rabbitmq-prepare":
		return prepare(c, args[1])
	case "rabbitmq-restore-check":
		return restoreCheck(c, args[1])
	case "rabbitmq-receipt-path":
		path, err := receiptPath(c)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, path)
		return err
	}
	p, err := load(args[1])
	if err != nil {
		return err
	}
	switch action {
	case "rabbitmq-plan-check":
		return p.check(c, len(args) == 3 && args[2] == "applied")
	case "rabbitmq-ready":
		return ready(c, p, len(args) == 3 && args[2] == "restore")
	}
	return errors.New("unknown RabbitMQ operation")
}
