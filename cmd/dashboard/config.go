package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	envDashboardAddr             = "DASHBOARD_ADDR"
	envCoordinatorURL            = "DASHBOARD_COORDINATOR_URL"
	envCoordinatorToken          = "DASHBOARD_COORDINATOR_TOKEN"
	envStaticDir                 = "DASHBOARD_STATIC_DIR"
	envEnvironment               = "DASHBOARD_ENVIRONMENT"
	envMaxSSEClients             = "DASHBOARD_MAX_SSE_CLIENTS"
	defaultDashboardAddr         = "127.0.0.1:8080"
	defaultCoordinatorURL        = "http://127.0.0.1:3051"
	defaultStaticDir             = "dashboard/frontend/dist"
	defaultEnvironment           = "production"
	defaultMaxSSEClients         = 16
	minCoordinatorTokenLength    = 64
	maxSSEClientsFixture         = 256
	maxEnvironmentConfigTextSize = 64
)

// config is the validated runtime configuration of the dashboard service.
type config struct {
	// Addr is always a loopback listener. Only 127.0.0.1 is accepted.
	Addr string
	// CoordinatorURL is the base URL of the coordinator REST API.
	CoordinatorURL *url.URL
	// CoordinatorToken is a server-only credential. It is never sent to the
	// browser, included in a response body, or written to logs.
	CoordinatorToken string
	StaticDir        string
	Environment      string
	MaxSSEClients    int
}

// loadConfig reads and validates the dashboard environment. It accepts an
// injected lookup function so callers control where values come from.
func loadConfig(getenv func(string) string) (config, error) {
	addr, err := parseDashboardAddr(getenv(envDashboardAddr))
	if err != nil {
		return config{}, err
	}

	coordinatorURL, err := parseCoordinatorURL(getenv(envCoordinatorURL))
	if err != nil {
		return config{}, err
	}

	token := getenv(envCoordinatorToken)
	if token == "" {
		return config{}, fmt.Errorf(
			"%s is required and must be the coordinator read-only token (openssl rand -hex 32)",
			envCoordinatorToken,
		)
	}
	if err := validateSecret(envCoordinatorToken, token); err != nil {
		return config{}, err
	}

	staticDir := getenv(envStaticDir)
	if staticDir == "" {
		staticDir = defaultStaticDir
	}
	if strings.TrimSpace(staticDir) != staticDir {
		return config{}, fmt.Errorf("%s must not have surrounding whitespace", envStaticDir)
	}
	if strings.ContainsFunc(staticDir, func(r rune) bool { return r == 0 || r == '\n' || r == '\r' }) {
		return config{}, fmt.Errorf("%s contains invalid characters", envStaticDir)
	}

	environment := getenv(envEnvironment)
	if environment == "" {
		environment = defaultEnvironment
	}
	if err := validateEnvironment(environment); err != nil {
		return config{}, err
	}

	maxSSEClients, err := parseMaxSSEClients(getenv(envMaxSSEClients))
	if err != nil {
		return config{}, err
	}

	return config{
		Addr:             addr,
		CoordinatorURL:   coordinatorURL,
		CoordinatorToken: token,
		StaticDir:        staticDir,
		Environment:      environment,
		MaxSSEClients:    maxSSEClients,
	}, nil
}

// parseDashboardAddr enforces loopback-only listening. Only host 127.0.0.1 and
// a real numeric port in 1-65535 are accepted; wildcard and external hosts are
// rejected at startup.
func parseDashboardAddr(raw string) (string, error) {
	if raw == "" {
		return defaultDashboardAddr, nil
	}
	if strings.TrimSpace(raw) != raw {
		return "", fmt.Errorf("%s must not have surrounding whitespace", envDashboardAddr)
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return "", fmt.Errorf("%s must be 127.0.0.1:port, got %q", envDashboardAddr, raw)
	}
	if host != "127.0.0.1" {
		return "", fmt.Errorf(
			"%s must listen on loopback 127.0.0.1 only, got host %q", envDashboardAddr, host,
		)
	}
	if !allDigits(port) {
		return "", fmt.Errorf(
			"%s port must be a number in 1-65535, got %q", envDashboardAddr, port,
		)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", fmt.Errorf(
			"%s port must be a number in 1-65535, got %q", envDashboardAddr, port,
		)
	}
	return raw, nil
}

// parseCoordinatorURL validates the base URL used for upstream read-only
// requests. Credentials in the URL, query strings and fragments are rejected.
func parseCoordinatorURL(raw string) (*url.URL, error) {
	if raw == "" {
		raw = defaultCoordinatorURL
	}
	if strings.TrimSpace(raw) != raw {
		return nil, fmt.Errorf("%s must not have surrounding whitespace", envCoordinatorURL)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid URL", envCoordinatorURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("%s must use http or https", envCoordinatorURL)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("%s must include a host", envCoordinatorURL)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%s must not include credentials", envCoordinatorURL)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, fmt.Errorf("%s must not include a query or fragment", envCoordinatorURL)
	}
	if parsed.Hostname() == "" {
		return nil, fmt.Errorf("%s must include a host", envCoordinatorURL)
	}
	if port := parsed.Port(); port != "" {
		if !allDigits(port) {
			return nil, fmt.Errorf("%s has an invalid port", envCoordinatorURL)
		}
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return nil, fmt.Errorf("%s port must be a number in 1-65535", envCoordinatorURL)
		}
	} else if strings.HasSuffix(parsed.Host, ":") {
		return nil, fmt.Errorf("%s has an invalid port", envCoordinatorURL)
	}
	if parsed.Path == "" {
		parsed.Path = "/"
	}
	parsed.RawPath = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if parsed.Path == "" {
		parsed.Path = "/"
	}
	return parsed, nil
}

// validateSecret requires the same shape as coordinator tokens: at least 64
// characters without whitespace or control characters.
func validateSecret(name, value string) error {
	if len(value) < minCoordinatorTokenLength {
		return fmt.Errorf(
			"%s must be at least %d characters (openssl rand -hex 32)",
			name, minCoordinatorTokenLength,
		)
	}
	if strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return errors.New(name + " must not contain whitespace or control characters")
	}
	return nil
}

func validateEnvironment(value string) error {
	if len(value) == 0 {
		return fmt.Errorf("%s must not be empty", envEnvironment)
	}
	if utf8.RuneCountInString(value) > maxEnvironmentConfigTextSize {
		return fmt.Errorf(
			"%s must be at most %d characters", envEnvironment, maxEnvironmentConfigTextSize,
		)
	}
	if strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r)
	}) {
		return fmt.Errorf("%s must not contain control characters", envEnvironment)
	}
	return nil
}

func parseMaxSSEClients(raw string) (int, error) {
	if raw == "" {
		return defaultMaxSSEClients, nil
	}
	if !allDigits(raw) {
		return 0, fmt.Errorf(
			"%s must be a number in 1-%d, got %q", envMaxSSEClients, maxSSEClientsFixture, raw,
		)
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > maxSSEClientsFixture {
		return 0, fmt.Errorf(
			"%s must be a number in 1-%d, got %q", envMaxSSEClients, maxSSEClientsFixture, raw,
		)
	}
	return value, nil
}
