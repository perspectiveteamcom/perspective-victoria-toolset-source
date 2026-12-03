package deployment

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Settings struct {
	Slug, Architecture                              string
	Runtime, Endpoint, Hostname, Environment        string
	MagentoRoot, AgentRoot, NodeName, PHPVersion    string
	Network, Namespace, LogPVC, NginxStatusURL      string
	Binaries, Output, ScrapeConfig, GatewayRegistry string
	Features                                        []string
	Provider                                        string
	SampleRate                                      float64
	AllowHTTP                                       bool
}

func parseSettings(args []string) (Settings, bool, error) {
	var s Settings
	if len(args) == 0 {
		return s, false, errors.New("provide a project slug")
	}
	s.Slug = args[0]
	f := flag.NewFlagSet("render-project", flag.ContinueOnError)
	config := f.String("config", "", "project settings YAML")
	check := f.Bool("check", false, "validate project settings")
	f.BoolVar(&s.AllowHTTP, "allow-http", false, "allow a private HTTP collector")
	fields := map[string]*string{"architecture": &s.Architecture, "gateway_registry": &s.GatewayRegistry, "runtime": &s.Runtime, "endpoint": &s.Endpoint, "hostname": &s.Hostname, "environment": &s.Environment, "magento_root": &s.MagentoRoot, "agent_root": &s.AgentRoot, "node_name": &s.NodeName, "php_version": &s.PHPVersion, "network": &s.Network, "namespace": &s.Namespace, "log_pvc": &s.LogPVC, "nginx_status_url": &s.NginxStatusURL, "binaries": &s.Binaries, "output": &s.Output, "scrape_config": &s.ScrapeConfig, "tracing_provider": &s.Provider}
	s.Runtime = "native"
	s.GatewayRegistry = "observability"
	s.Environment = "production"
	s.AgentRoot = "/opt/observability/" + s.Slug
	s.NodeName = s.Slug + "-app-1"
	s.Namespace = s.Slug
	for key, dest := range fields {
		f.StringVar(dest, strings.ReplaceAll(key, "_", "-"), *dest, key)
	}
	features := f.String("features", "", "comma-separated features")
	f.Float64Var(&s.SampleRate, "trace-sample-rate", 0.1, "trace sample rate")
	if err := f.Parse(args[1:]); err != nil {
		return s, false, err
	}
	if f.NArg() > 0 {
		return s, false, errors.New("unexpected project arguments")
	}
	explicit := map[string]bool{}
	f.Visit(func(v *flag.Flag) { explicit[strings.ReplaceAll(v.Name, "-", "_")] = true })
	if *config != "" {
		data, err := os.ReadFile(*config)
		if err != nil {
			return s, false, err
		}
		var raw map[string]any
		if err = yaml.Unmarshal(data, &raw); err != nil {
			return s, false, err
		}
		if raw == nil {
			return s, false, errors.New("project settings must be a mapping")
		}
		for k, v := range raw {
			dest := fields[k]
			if dest == nil && k != "features" && k != "trace_sample_rate" {
				return s, false, fmt.Errorf("unknown project setting %s", k)
			}
			if explicit[k] || v == nil {
				continue
			}
			switch k {
			case "features":
				switch value := v.(type) {
				case string:
					*features = value
				case []any:
					for _, item := range value {
						value, ok := item.(string)
						if !ok {
							return s, false, errors.New("invalid feature name")
						}
						s.Features = append(s.Features, value)
					}
				default:
					return s, false, errors.New("features must be a list or comma-separated string")
				}
			case "trace_sample_rate":
				switch n := v.(type) {
				case int:
					s.SampleRate = float64(n)
				case float64:
					s.SampleRate = n
				default:
					return s, false, errors.New("trace_sample_rate must be numeric")
				}
			default:
				text, ok := v.(string)
				if !ok {
					return s, false, fmt.Errorf("%s must be a string", k)
				}
				if k == "binaries" || k == "output" || k == "scrape_config" {
					if !filepath.IsAbs(text) {
						text = filepath.Join(filepath.Dir(*config), text)
					}
					text, err = filepath.Abs(text)
					if err != nil {
						return s, false, err
					}
				}
				*dest = text
			}
		}
	}
	if s.Runtime == "hypernode" && !explicit["agent_root"] {
		s.AgentRoot = "/data/web/observability-" + s.Slug
	}
	if *features != "" {
		for _, name := range strings.Split(*features, ",") {
			if name = strings.TrimSpace(name); name != "" {
				s.Features = append(s.Features, name)
			}
		}
	}
	if s.Provider == "" {
		s.Provider = "none"
		if s.Tracing() {
			s.Provider = "otel"
		}
	}
	return s, *check, s.Validate()
}

func (s Settings) Rate() string {
	value := strconv.FormatFloat(s.SampleRate, 'g', -1, 64)
	if !strings.ContainsAny(value, ".e") {
		value += ".0"
	}
	return value
}
