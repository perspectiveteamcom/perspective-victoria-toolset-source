package magento

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"victoria/observability-agent/internal/hostconfig"
)

type browserPlan struct {
	Format                   int
	Path, Scope, After       string
	ScopeID                  *int `json:"scope_id"`
	Enabled, Change, Blocked *bool
	Stores                   []struct {
		Code    string
		Enabled bool
	}
}

func browserSummary(path string, applied bool, out io.Writer) error {
	var p browserPlan
	if err := hostconfig.Read(path, &p); err != nil {
		return err
	}
	if p.Format != 1 || p.Path != "observability/browser/enabled" || p.Scope != "default" || p.ScopeID == nil || *p.ScopeID != 0 || p.After != "1" || p.Enabled == nil || p.Change == nil || p.Blocked == nil {
		return errors.New("invalid Magento browser configuration plan")
	}
	if *p.Blocked {
		return errors.New("RUM disabled in locked Magento deployment configuration")
	}
	if applied && !*p.Enabled {
		return errors.New("default Magento browser configuration remains disabled")
	}
	if *p.Change {
		fmt.Fprintln(out, "RUM буде ввімкнено у default scope.")
	} else {
		fmt.Fprintln(out, "RUM вже ввімкнено у default scope.")
	}
	if applied {
		var disabled []string
		for _, s := range p.Stores {
			if !s.Enabled {
				disabled = append(disabled, s.Code)
			}
		}
		if len(disabled) > 0 {
			fmt.Fprintln(out, "RUM вимкнений для store views:", strings.Join(disabled, ", "))
		}
	}
	return nil
}

type retentionItem struct {
	Scope, Path, After string
	ID                 *int
	Before             *string
}
type retentionPlan struct {
	Format           int
	Minutes          int `json:"minimum_minutes"`
	Changes, Blocked []retentionItem
	Sufficient       *bool
}

var historyPath = regexp.MustCompile(`^system/cron/[A-Za-z0-9_]+/history_(success|failure)_lifetime$`)

func retentionSummary(path string, applied bool, out io.Writer) error {
	var p retentionPlan
	if err := hostconfig.Read(path, &p); err != nil {
		return err
	}
	return p.summary(applied, out)
}

// CronRetention validates the Magento response before any changes are offered.
func CronRetention(raw []byte, applied bool, out io.Writer) (bool, error) {
	var p retentionPlan
	if err := json.Unmarshal(raw, &p); err != nil {
		return false, errors.New("invalid cron retention response from Magento")
	}
	if err := p.summary(applied, out); err != nil {
		return false, err
	}
	return *p.Sufficient, nil
}

func (p retentionPlan) summary(applied bool, out io.Writer) error {
	if p.Format != 1 || p.Minutes < 1500 || p.Changes == nil || p.Blocked == nil || p.Sufficient == nil || len(p.Changes)+len(p.Blocked) > 10000 {
		return errors.New("invalid cron retention plan")
	}
	fmt.Fprintf(out, "Cron history: потрібно щонайменше %d хвилин для всіх груп і scopes.\n", p.Minutes)
	for _, group := range [][]retentionItem{p.Blocked, p.Changes} {
		for _, v := range group {
			if v.ID == nil || *v.ID < 0 || (v.Scope != "default" && v.Scope != "websites" && v.Scope != "stores") || !historyPath.MatchString(v.Path) {
				return errors.New("unexpected retention path or scope")
			}
		}
	}
	for _, v := range p.Blocked {
		fmt.Fprintf(out, "LOCKED %s:%d %s\n", v.Scope, *v.ID, v.Path)
	}
	if len(p.Blocked) > 0 {
		return errors.New("low cron retention is locked in deployment configuration")
	}
	for _, v := range p.Changes {
		if v.After != strconv.Itoa(p.Minutes) {
			return errors.New("unexpected retention value")
		}
		before := "успадковано"
		if v.Before != nil {
			before = strconv.Quote(*v.Before)
		}
		fmt.Fprintf(out, "%s:%d %s: %s → %s\n", v.Scope, *v.ID, v.Path, before, v.After)
	}
	if *p.Sufficient != (len(p.Changes) == 0) || applied && !*p.Sufficient {
		return errors.New("inconsistent or insufficient cron retention")
	}
	fmt.Fprintln(out, "Для повного вікна 24h потрібна доба успішних heartbeat-перевірок.")
	return nil
}
