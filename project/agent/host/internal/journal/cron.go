package journal

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
)

type cronOriginal struct {
	SHA    string `json:"sha256"`
	Absent bool   `json:"absent"`
}

func cronState(dir string) (cronOriginal, error) {
	sum, err := hash(filepath.Join(dir, "crontab.before"))
	return cronOriginal{sum, exists(filepath.Join(dir, "crontab.absent"))}, err
}
func CronIntent(dir, expected, next string) error {
	original, err := cronState(dir)
	if err != nil {
		return err
	}
	receipt := filepath.Join(dir, "cron-original.json")
	var saved cronOriginal
	switch err := read(receipt, &saved); {
	case err == nil:
		if saved != original {
			return errors.New("original crontab backup changed")
		}
	case os.IsNotExist(err):
		if err = SyncTree(dir); err != nil {
			return err
		}
		if err = Durable(receipt, original); err != nil {
			return err
		}
	default:
		return err
	}
	path := filepath.Join(dir, "cron-intents.json")
	var values []string
	if err = read(path, &values); err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, file := range []string{filepath.Join(dir, "crontab.before"), expected, next} {
		sum, err := hash(file)
		if err != nil {
			return err
		}
		if !slices.Contains(values, sum) {
			values = append(values, sum)
		}
	}
	if err = SyncTree(dir); err != nil {
		return err
	}
	return Durable(path, values)
}
func CronCheck(dir, current string, absent bool) error {
	var values []string
	if err := read(filepath.Join(dir, "cron-intents.json"), &values); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var saved cronOriginal
	if err := read(filepath.Join(dir, "cron-original.json"), &saved); err != nil {
		return err
	}
	actual, err := cronState(dir)
	if err != nil || actual != saved {
		return errors.New("original crontab backup changed")
	}
	if absent && !saved.Absent {
		return errors.New("crontab was removed outside this deployment; it will not be recreated")
	}
	sum, err := hash(current)
	if err != nil {
		return err
	}
	if !slices.Contains(values, sum) {
		return errors.New("crontab changed outside this deployment; it will not be overwritten")
	}
	return nil
}
