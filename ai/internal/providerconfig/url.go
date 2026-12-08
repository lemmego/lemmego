package providerconfig

import (
	"net/url"
	"strings"
)

func ValidateHTTPS(value, defaultValue string) (string, bool) {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if value == "" {
		return defaultValue, true
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	if parsed.Scheme != "https" && parsed.Hostname() != "localhost" && parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "::1" {
		return "", false
	}
	return value, true
}
