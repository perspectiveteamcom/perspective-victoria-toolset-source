package main

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	email         = regexp.MustCompile("(?i)[A-Z0-9._%+-]+@[A-Z0-9.-]+[.][A-Z]{2,}")
	secretPath    = regexp.MustCompile("(?i)/(token|key|sid|session|password|secret|authorization)/[^/]+")
	idSegment     = regexp.MustCompile("(?i)^[a-f0-9-]{32,}$")
	pathControl   = regexp.MustCompile("[\\x00-\\x20\\x7f\\\\?#]")
	control       = regexp.MustCompile("[\\x00-\\x1f\\x7f]")
	embeddedURL   = regexp.MustCompile("(?i)https?://[^\\s\"'<>]+")
	authorization = regexp.MustCompile("(?i)\\b(Bearer|Basic)\\s+[a-z0-9+/_=.-]+")
	credential    = regexp.MustCompile("(?i)\\b(password|authorization|token|secret|cookie)\\s*[=:]\\s*(?:\"[^\"]*\"|'[^']*'|[^\\s,;]+)")
)

func bounded(s string, size int) string {
	if len(s) <= size {
		return s
	}
	for size > 0 && !utf8.RuneStart(s[size]) {
		size--
	}
	return s[:size]
}
func pagePath(value string) string {
	if i := strings.IndexAny(value, "?#"); i >= 0 {
		value = value[:i]
	}
	// An invalid percent escape must not prevent decoding other escapes.
	var decoded strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '%' && i+2 < len(value) {
			if n, err := strconv.ParseUint(value[i+1:i+3], 16, 8); err == nil {
				decoded.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		decoded.WriteByte(value[i])
	}
	value = pathControl.ReplaceAllString(strings.ToValidUTF8(decoded.String(), "\uFFFD"), "_")
	value = email.ReplaceAllString(value, "[email]")
	value = secretPath.ReplaceAllString(value, "/${1}/[redacted]")
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return "/"
	}
	parts := strings.Split(value, "/")
	for i, s := range parts {
		if idSegment.MatchString(s) {
			parts[i] = "[id]"
		}
	}
	return bounded(strings.Join(parts, "/"), 512)
}
func sourceURL(value string) string {
	// Only the authority needs URL parsing. Keep the raw path for sanitization.
	i := strings.Index(value, "://")
	if i < 0 {
		return ""
	}
	scheme := strings.ToLower(value[:i])
	if scheme != "http" && scheme != "https" {
		return ""
	}
	rest := value[i+3:]
	path := "/"
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		path = rest[j:]
		rest = rest[:j]
	}
	u, err := url.Parse(scheme + "://" + rest)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return ""
		}
		if n > 0 {
			host += ":" + strconv.FormatUint(n, 10)
		}
	}
	return bounded(scheme+"://"+host+pagePath(path), 256)
}

func safeMessage(value string) string {
	value = embeddedURL.ReplaceAllStringFunc(value, sourceURL)
	value = authorization.ReplaceAllString(value, "${1} [redacted]")
	value = email.ReplaceAllString(value, "[email]")
	value = credential.ReplaceAllString(value, "${1}=[redacted]")
	return bounded(control.ReplaceAllString(value, " "), 256)
}
