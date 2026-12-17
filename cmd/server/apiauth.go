package main

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	envAPIToken       = "COORDINATOR_API_TOKEN"
	envAPIReadToken   = "COORDINATOR_API_READ_TOKEN"
	envAPIReadOnlyAlt = "COORDINATOR_API_READONLY_TOKEN"
	envAPIInsecure    = "COORDINATOR_API_INSECURE"
	envHTTPAddr       = "COORDINATOR_HTTP_ADDR"

	// httpAddr is the default REST listener. It stays on loopback unless
	// COORDINATOR_HTTP_ADDR says otherwise (for example inside a container
	// that a reverse proxy reaches over a private network).
	httpAddr = "127.0.0.1:3051"

	// minAPITokenLength matches `openssl rand -hex 32` (64 hex characters).
	minAPITokenLength = 64
)

// apiAuthSettings is the validated REST authentication configuration.
type apiAuthSettings struct {
	// Token protects /api/v1 with full read-write access; empty only when
	// Insecure is true.
	Token string
	// ReadToken, when set, allows only read-only GET/HEAD requests. It is
	// optional and must differ from Token.
	ReadToken string
	Insecure  bool
}

// loadAPIAuth reads the REST authentication configuration. A write-capable
// token is required by default; an optional distinct read-only token can be
// configured for monitoring clients. COORDINATOR_API_INSECURE=true disables
// authentication only for a loopback listener and never together with either
// token. There is no automatic fallback to the insecure mode.
func loadAPIAuth(getenv func(string) string, listenAddr string) (apiAuthSettings, error) {
	token := getenv(envAPIToken)
	readToken := getenv(envAPIReadToken)
	alias := getenv(envAPIReadOnlyAlt)
	readTokenEnv := envAPIReadToken
	if readToken == "" {
		readToken = alias
		if readToken != "" {
			readTokenEnv = envAPIReadOnlyAlt
		}
	} else if alias != "" && !sameSecret(alias, readToken) {
		return apiAuthSettings{}, fmt.Errorf(
			"%s and %s are contradictory; set only one", envAPIReadToken, envAPIReadOnlyAlt,
		)
	}
	insecure, err := parseInsecureFlag(getenv(envAPIInsecure))
	if err != nil {
		return apiAuthSettings{}, err
	}

	switch {
	case insecure && token != "":
		return apiAuthSettings{}, fmt.Errorf(
			"%s and %s=true are contradictory; set only one", envAPIToken, envAPIInsecure,
		)
	case insecure && readToken != "":
		return apiAuthSettings{}, fmt.Errorf(
			"%s and %s=true are contradictory; set only one", readTokenEnv, envAPIInsecure,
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

	if err := validateAPIToken(envAPIToken, token); err != nil {
		return apiAuthSettings{}, err
	}
	if readToken != "" {
		if err := validateAPIToken(readTokenEnv, readToken); err != nil {
			return apiAuthSettings{}, err
		}
		if sameSecret(token, readToken) {
			return apiAuthSettings{}, fmt.Errorf(
				"%s must differ from %s", readTokenEnv, envAPIToken,
			)
		}
	}
	return apiAuthSettings{Token: token, ReadToken: readToken}, nil
}

func validateAPIToken(name, value string) error {
	if len(value) < minAPITokenLength {
		return fmt.Errorf(
			"%s must be at least %d characters (openssl rand -hex 32)", name, minAPITokenLength,
		)
	}
	if strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return errors.New(name + " must not contain whitespace or control characters")
	}
	return nil
}

func sameSecret(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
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
