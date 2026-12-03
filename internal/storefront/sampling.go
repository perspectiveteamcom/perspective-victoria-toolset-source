package storefront

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"victoria/internal/checkout"
)

type object = map[string]any

func randomID(n int) (string, error) {
	b := make([]byte, n)
	_, e := rand.Read(b)
	return hex.EncodeToString(b), e
}
func sampled(count int) ([]string, error) {
	root, err := checkout.Root()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(root, "images.lock.json"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		Images map[string]struct{ Reference string }
	}
	if err = json.Unmarshal(b, &lock); err != nil {
		return nil, err
	}
	image := lock.Images["collector"].Reference
	if image == "" {
		return nil, errors.New("missing Collector image lock")
	}
	tmp, err := os.MkdirTemp("", "trace-id-selection-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	config := object{"receivers": object{"otlp": object{"protocols": object{"http": object{"endpoint": "0.0.0.0:4318"}}}}, "processors": object{"probabilistic_sampler": object{"mode": "hash_seed", "hash_seed": 17161, "sampling_percentage": 0.1}}, "exporters": object{"debug": object{"verbosity": "detailed", "sampling_initial": 10000, "sampling_thereafter": 1}}, "service": object{"pipelines": object{"traces": object{"receivers": []string{"otlp"}, "processors": []string{"probabilistic_sampler"}, "exporters": []string{"debug"}}}}}
	path := filepath.Join(tmp, "collector.yaml")
	b, err = json.Marshal(config)
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(path, b, 0644); err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0644); err != nil {
		return nil, err
	}
	id, err := randomID(8)
	if err != nil {
		return nil, err
	}
	name := "live-trace-id-selection-" + id
	cmd := exec.Command("docker", "run", "--rm", "-d", "--name", name, "--memory=256m", "-p", "127.0.0.1::4318", "-v", path+":/etc/otelcol/config.yaml:ro", image, "--config=/etc/otelcol/config.yaml")
	if err = cmd.Run(); err != nil {
		return nil, fmt.Errorf("start disposable Collector: %w", err)
	}
	defer exec.Command("docker", "rm", "-f", name).Run()
	port, err := exec.Command("docker", "port", name, "4318/tcp").Output()
	if err != nil {
		return nil, err
	}
	_, p, _ := strings.Cut(strings.TrimSpace(string(port)), ":")
	u := "http://127.0.0.1:" + p + "/v1/traces"
	client := http.Client{Timeout: 10 * time.Second}
	post := func(b []byte) error {
		r, e := client.Post(u, "application/json", bytes.NewReader(b))
		if e != nil {
			return e
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			return fmt.Errorf("local Collector HTTP %d", r.StatusCode)
		}
		return nil
	}
	for i := 0; i < 50; i++ {
		if err = post([]byte("{}")); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return nil, err
	}
	candidates := map[string]bool{}
	selected := []string{}
	pattern := regexp.MustCompile(`Trace ID\s*:\s*([0-9a-f]{32})`)
	for batch := 0; batch < 10; batch++ {
		spans := make([]object, 1000)
		now := time.Now().UnixNano()
		for i := range spans {
			id, e := randomID(16)
			if e != nil {
				return nil, e
			}
			sid, e := randomID(8)
			if e != nil {
				return nil, e
			}
			candidates[id] = true
			spans[i] = object{"traceId": id, "spanId": sid, "name": "local-sampling-selection", "startTimeUnixNano": strconv.FormatInt(now, 10), "endTimeUnixNano": strconv.FormatInt(now+1000, 10)}
		}
		data, _ := json.Marshal(object{"resourceSpans": []object{{"scopeSpans": []object{{"spans": spans}}}}})
		if err = post(data); err != nil {
			return nil, err
		}
		logs, err := exec.Command("docker", "logs", name).CombinedOutput()
		if err != nil {
			return nil, err
		}
		for _, m := range pattern.FindAllStringSubmatch(string(logs), -1) {
			if candidates[m[1]] {
				delete(candidates, m[1])
				selected = append(selected, m[1])
				if len(selected) == count {
					return selected, nil
				}
			}
		}
	}
	return nil, errors.New("not enough sampled IDs from the pinned Collector")
}
