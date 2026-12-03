package deployment

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	slugPattern    = regexp.MustCompile("^[a-z][a-z0-9-]{1,47}$")
	hostPattern    = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9.-]*$")
	nsPattern      = regexp.MustCompile("^([a-z0-9][a-z0-9-]{0,61}[a-z0-9]|[a-z0-9])$")
	nodePattern    = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$")
	envPattern     = regexp.MustCompile("^[A-Za-z0-9_.-]+$")
	networkPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]*$")
	pathPattern    = regexp.MustCompile("^/[A-Za-z0-9_./-]+$")
	originPattern  = regexp.MustCompile(`^https?://(\[[0-9a-fA-F:]+\]|[a-zA-Z0-9.-]+)(:[0-9]+)?/?$`)
	dnsInvalid     = regexp.MustCompile("[^a-z0-9-]")
)

func (s Settings) Has(name string) bool { return slices.Contains(s.Features, name) }
func (s Settings) Tracing() bool        { return s.Has("traces") || s.Has("otel") }
func (s Settings) Module() string {
	if !s.Tracing() || s.Provider != "otel" {
		return ""
	}
	if s.PHPVersion == "7.4" || s.PHPVersion == "8.0" {
		return "ObservabilityCompat"
	}
	return "ObservabilityOtel"
}
func (s Settings) Validate() error {
	if !regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*(?::[0-9]+)?(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*/?$`).MatchString(s.GatewayRegistry) {
		return errors.New("invalid gateway registry prefix")
	}

	if s.Architecture != "" && s.Architecture != "amd64" && s.Architecture != "arm64" {
		return errors.New("unknown native architecture")
	}
	if !slugPattern.MatchString(s.Slug) {
		return errors.New("invalid project slug")
	}
	if !slices.Contains([]string{"native", "docker", "warden", "kubernetes", "hypernode"}, s.Runtime) {
		return errors.New("invalid runtime")
	}
	if s.Runtime == "hypernode" {
		u, err := url.Parse(s.Endpoint)
		if err != nil {
			return err
		}
		if u.Scheme != "https" {
			return errors.New("hypernode requires an HTTPS central origin")
		}
		if !strings.HasPrefix(s.AgentRoot, "/data/web/") || strings.Contains(s.AgentRoot, "public_html") {
			return errors.New("hypernode agent_root must be an app-owned path outside the document root, e.g. /data/web/observability-" + s.Slug)
		}
		if !pathPattern.MatchString(s.MagentoRoot) || strings.Trim(s.MagentoRoot, "/") == "" {
			return errors.New("hypernode requires the absolute Magento root")
		}
	}
	for _, feature := range s.Features {
		if !slices.Contains([]string{"otel", "traces", "rum", "infrastructure", "profiles", "releases"}, feature) {
			return fmt.Errorf("unknown feature %q", feature)
		}
	}
	if s.Provider != "none" && s.Provider != "otel" || s.Tracing() != (s.Provider == "otel") {
		return errors.New("tracing provider must match the selected features")
	}
	if math.IsNaN(s.SampleRate) || s.SampleRate < 0 || s.SampleRate > 1 {
		return errors.New("trace_sample_rate must be between 0 and 1")
	}
	if s.Has("profiles") && !s.Tracing() {
		return errors.New("profiles requires traces")
	}
	if s.PHPVersion != "" || s.Tracing() {
		if !slices.Contains([]string{"7.4", "8.0", "8.1", "8.2", "8.3", "8.4", "8.5"}, s.PHPVersion) {
			return errors.New("provide a supported PHP version")
		}
	}
	for _, p := range []string{s.MagentoRoot, s.AgentRoot} {
		parts := strings.Split(p, "/")
		if !pathPattern.MatchString(p) || strings.Trim(p, "/") == "" || slices.Contains(parts, ".") || slices.Contains(parts, "..") {
			return errors.New("invalid Magento or agent directory")
		}
	}
	if !nodePattern.MatchString(s.NodeName) || !nsPattern.MatchString(s.Namespace) || !envPattern.MatchString(s.Environment) || !hostPattern.MatchString(s.Hostname) {
		return errors.New("invalid node, namespace, environment or hostname")
	}
	if (s.Network != "" || s.Runtime == "docker" || s.Runtime == "warden") && !networkPattern.MatchString(s.Network) {
		return errors.New("invalid or missing application network")
	}
	if !originPattern.MatchString(s.Endpoint) {
		return errors.New("endpoint must be an HTTP(S) origin")
	}
	u, err := url.Parse(s.Endpoint)
	if err != nil {
		return err
	}
	if u.Scheme != "https" && !s.AllowHTTP {
		return errors.New("use HTTPS or explicitly allow private HTTP")
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return errors.New("invalid endpoint port")
		}
	}
	return nil
}
func boundedName(value string, limit int) string {
	base := strings.Trim(dnsInvalid.ReplaceAllString(strings.ToLower(value), "-"), "-")
	if base == value && len(value) <= limit {
		return value
	}
	return strings.TrimRight(base[:min(len(base), limit-13)], "-") + fmt.Sprintf("-%x", sha256.Sum256([]byte(value)))[:13]
}
func grafanaPrefix(value string) string {
	if len(value) <= 31 {
		return value
	}
	return fmt.Sprintf("%s-%x", value[:18], sha256.Sum256([]byte(value)))[:31]
}
