package sqlprobe

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"victoria/observability-agent/internal/hostconfig"
)

func Run(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("provide database probe and settings")
	}
	c, err := hostconfig.Load(args[1])
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "cron-db-defaults":
		return defaults(c, out)
	case "cron-db-probe":
		return cronProbe(ctx, c, out)
	case "mysql-probe":
		if len(args) != 3 {
			return errors.New("provide staged agent directory")
		}
		return mysql(ctx, c, args[2], out)
	}
	return errors.New("unknown database probe")
}
