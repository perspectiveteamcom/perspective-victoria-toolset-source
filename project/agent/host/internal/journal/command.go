package journal

import (
	"errors"
	"io"
	"strconv"
)

func Run(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("specify a journal operation and state or backup directory")
	}
	op, dir := args[0], args[1]
	params := args[2:]
	switch op {
	case "managed-check-all", "managed-unchanged", "managed-record":
		return managed(op, dir, params)
	case "deployment-guard":
		if len(params) == 0 {
			return Guard(dir)
		}
	case "deployment-report":
		if len(params) == 0 {
			return Report(dir, out)
		}
	case "deployment-step":
		if len(params) >= 2 {
			return Step(dir, params[0], params[1], params[2:])
		}
	case "deployment-file-check":
		if len(params) == 0 {
			return Check(dir)
		}
	case "deployment-file-install":
		if len(params) == 3 {
			mode, err := strconv.ParseUint(params[2], 8, 12)
			if err != nil {
				return err
			}
			return Install(dir, params[0], params[1], uint32(mode))
		}
	case "deployment-files-restore":
		if len(params) == 0 {
			return Restore(dir)
		}
	case "deployment-cron-intent":
		if len(params) == 2 {
			return CronIntent(dir, params[0], params[1])
		}
	case "deployment-cron-check":
		if len(params) == 1 || len(params) == 2 && (params[1] == "0" || params[1] == "1") {
			return CronCheck(dir, params[0], len(params) == 2 && params[1] == "1")
		}
	}
	return errors.New("invalid journal operation or arguments: " + op)
}
