// Package natsconn centralizes the NATS TLS and user/password configuration
// shared by the coordinator and the worker.
package natsconn

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/nats-io/nats.go"
)

const (
	// CoordinatorInboxPrefix is the only inbox namespace the coordinator may
	// subscribe to. The server grants it explicitly in the authorization
	// configuration.
	CoordinatorInboxPrefix = "_INBOX_coordinator"
	// WorkerInboxPrefix is the only inbox namespace the worker may subscribe
	// to. It is separate from the coordinator inbox so neither identity can
	// read the other's replies.
	WorkerInboxPrefix = "_INBOX_worker"

	defaultURL = "nats://127.0.0.1:4222"
)

// Config is the validated NATS connection configuration for one identity.
type Config struct {
	URL      string
	User     string
	Password string
	CAFile   string
	Insecure bool
}

type envNames struct {
	url      string
	user     string
	password string
	ca       string
	insecure string
}

func namesFor(prefix string) envNames {
	prefix = strings.ToUpper(strings.TrimSpace(prefix))
	if prefix == "" {
		prefix = "NATS"
	}
	return envNames{
		url:      prefix + "_NATS_URL",
		user:     prefix + "_NATS_USER",
		password: prefix + "_NATS_PASSWORD",
		ca:       prefix + "_NATS_CA",
		insecure: prefix + "_NATS_INSECURE",
	}
}

// Load reads and validates the NATS environment for the given prefix, such as
// "COORDINATOR" or "WORKER". Errors name the offending variables but never
// include their values.
func Load(getenv func(string) string, prefix string) (Config, error) {
	names := namesFor(prefix)

	rawURL := strings.TrimSpace(getenv(names.url))
	if rawURL == "" {
		rawURL = defaultURL
	}

	insecureRaw := strings.TrimSpace(strings.ToLower(getenv(names.insecure)))
	var insecure bool
	switch insecureRaw {
	case "", "false":
		insecure = false
	case "true":
		insecure = true
	default:
		return Config{}, fmt.Errorf("%s must be true or false", names.insecure)
	}

	cfg := Config{
		URL:      rawURL,
		User:     strings.TrimSpace(getenv(names.user)),
		Password: strings.TrimSpace(getenv(names.password)),
		CAFile:   strings.TrimSpace(getenv(names.ca)),
		Insecure: insecure,
	}

	if err := validateConfig(cfg, names); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// Options builds the nats.Option list required by one identity. Name and
// Timeout are still supplied by the callers.
func Options(cfg Config, name, inboxPrefix string) ([]nats.Option, error) {
	names := namesFor("")
	if err := validateConfig(cfg, names); err != nil {
		return nil, err
	}
	if strings.TrimSpace(inboxPrefix) == "" {
		return nil, fmt.Errorf("%s: NATS inbox prefix is required", name)
	}

	if cfg.Insecure {
		return []nats.Option{
			nats.CustomInboxPrefix(inboxPrefix),
		}, nil
	}

	caData, err := os.ReadFile(cfg.CAFile)
	if err != nil {
		return nil, fmt.Errorf("%s: load NATS CA file: %w", name, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caData) {
		return nil, fmt.Errorf("%s: NATS CA file does not contain a PEM certificate", name)
	}

	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid NATS URL", name)
	}

	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: u.Hostname(),
	}

	return []nats.Option{
		nats.Secure(tlsConfig),
		nats.UserInfo(cfg.User, cfg.Password),
		nats.CustomInboxPrefix(inboxPrefix),
	}, nil
}

// Redacted returns scheme://host:port for logs. It never includes a user,
// password or any other URL component.
func Redacted(cfg Config) string {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "<redacted>"
	}
	return u.Scheme + "://" + u.Host
}

func validateConfig(cfg Config, names envNames) error {
	if strings.Contains(cfg.URL, ",") {
		return fmt.Errorf("%s must name exactly one server", names.url)
	}
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return fmt.Errorf("%s is not a valid URL", names.url)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "nats" && scheme != "tls" {
		return fmt.Errorf("%s must use the nats or tls scheme", names.url)
	}
	if u.User != nil {
		return fmt.Errorf(
			"%s must not contain credentials; set %s and %s instead",
			names.url,
			names.user,
			names.password,
		)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%s must include a host", names.url)
	}

	if cfg.Insecure {
		var combined []string
		if cfg.User != "" {
			combined = append(combined, names.user)
		}
		if cfg.Password != "" {
			combined = append(combined, names.password)
		}
		if cfg.CAFile != "" {
			combined = append(combined, names.ca)
		}
		if len(combined) > 0 {
			return fmt.Errorf(
				"%s=true cannot be combined with %s",
				names.insecure,
				strings.Join(combined, ", "),
			)
		}
		if !isLoopbackHost(host) {
			return fmt.Errorf(
				"%s=true is only allowed when the URL host is localhost or a loopback IP",
				names.insecure,
			)
		}
		return nil
	}

	if cfg.User == "" && cfg.Password == "" && cfg.CAFile == "" {
		return fmt.Errorf(
			"NATS TLS and authentication are not configured; set %s, %s and %s, or set %s=true for loopback development",
			names.user,
			names.password,
			names.ca,
			names.insecure,
		)
	}

	var missing []string
	if cfg.User == "" {
		missing = append(missing, names.user)
	}
	if cfg.Password == "" {
		missing = append(missing, names.password)
	}
	if cfg.CAFile == "" {
		missing = append(missing, names.ca)
	}
	if len(missing) > 0 {
		return fmt.Errorf(
			"incomplete NATS TLS configuration: missing %s",
			strings.Join(missing, ", "),
		)
	}

	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
