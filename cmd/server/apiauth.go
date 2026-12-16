package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	envAPIToken    = "COORDINATOR_API_TOKEN"
	envAPIInsecure = "COORDINATOR_API_INSECURE"
	envHTTPAddr    = "COORDINATOR_HTTP_ADDR"

	// httpAddr is the default REST listener. It stays on loopback unless
	// COORDINATOR_HTTP_ADDR says otherwise (for example inside a container
	// that a reverse proxy reaches over a private network).
	httpAddr = "127.0.0.1:3051"

	// minAPITokenLength matches `openssl rand -hex 32` (64 hex characters).
	minAPITokenLength = 64
)

// apiAuthSettings is the validated REST authentication configuration.
type apiAuthSettings struct {
	// Token protects /api/v1; empty only when Insecure is true.
	Token    string
	Insecure bool
}

// loadAPIAuth reads the REST authentication configuration. A token is
// required by default. COORDINATOR_API_INSECURE=true disables authentication
// only for a loopback listener and never together with a token. There is no
// automatic fallback to the insecure mode.
func loadAPIAuth(getenv func(string) string, listenAddr string) (apiAuthSettings, error) {
	token := getenv(envAPIToken)
	insecure, err := parseInsecureFlag(getenv(envAPIInsecure))
	if err != nil {
		return apiAuthSettings{}, err
	}

	switch {
	case insecure && token != "":
		return apiAuthSettings{}, fmt.Errorf(
			"%s and %s=true are contradictory; set only one", envAPIToken, envAPIInsecure,
		)
	case insecure:
		if !isLoopbackAddr(listenAddr) {
			return apiAuthSettings{}, fmt.Errorf(
				"%s=true is only allowed on a loopback listener, got %q", envAPIInsecure, listenAddr,
			)
		}
		return apiAuthSettings{Insecure: true}, nil
	case token == "":
		return apiAuthSettings{}, fmt.Errorf(
			"REST API authentication is not configured; set %s (openssl rand -hex 32) or %s=true for loopback development",
			envAPIToken, envAPIInsecure,
		)
	}

	if len(token) < minAPITokenLength {
		return apiAuthSettings{}, fmt.Errorf(
			"%s must be at least %d characters (openssl rand -hex 32)", envAPIToken, minAPITokenLength,
		)
	}
	if strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return apiAuthSettings{}, errors.New(envAPIToken + " must not contain whitespace or control characters")
	}
	return apiAuthSettings{Token: token}, nil
}

// loadHTTPAddr returns the REST listen address: COORDINATOR_HTTP_ADDR when set,
// otherwise the loopback default. The value must be host:port with a numeric
// port in 1-65535; the host may be empty, an IP or a name.
func loadHTTPAddr(getenv func(string) string) (string, error) {
	value := getenv(envHTTPAddr)
	if value == "" {
		return httpAddr, nil
	}
	_, port, err := net.SplitHostPort(value)
	if err != nil || strings.TrimSpace(value) != value {
		return "", fmt.Errorf("%s must be host:port, got %q", envHTTPAddr, value)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", fmt.Errorf("%s port must be a number in 1-65535, got %q", envHTTPAddr, port)
	}
	return value, nil
}

func parseInsecureFlag(value string) (bool, error) {
	switch strings.TrimSpace(value) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false, got %q", envAPIInsecure, value)
	}
}

// isLoopbackAddr reports whether addr's host is localhost or a loopback IP.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
