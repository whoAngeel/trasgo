package objectstore

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Environment variables read by LoadConfig. All are required except
// S3_FORCE_PATH_STYLE (default false).
const (
	EnvEndpoint        = "S3_ENDPOINT"
	EnvRegion          = "S3_REGION"
	EnvBucket          = "S3_BUCKET"
	EnvAccessKeyID     = "S3_ACCESS_KEY_ID"
	EnvSecretAccessKey = "S3_SECRET_ACCESS_KEY"
	EnvForcePathStyle  = "S3_FORCE_PATH_STYLE"
)

// ErrInvalidConfig reports a missing or invalid setting.
var ErrInvalidConfig = errors.New("invalid object storage config")

// bucketName follows the S3 general purpose bucket naming rules (lowercase
// letters, digits, dots and hyphens, 3-63 characters).
var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// Config holds the connection settings. String and GoString redact the
// secret so the config can be logged.
type Config struct {
	// Endpoint is the absolute http(s) URL of the S3 API. It is mandatory:
	// the client never falls back to the public AWS endpoints.
	Endpoint        string
	Region          string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	// ForcePathStyle addresses objects as <endpoint>/<bucket>/<key> instead
	// of <bucket>.<host>. Self-hosted stores usually need it.
	ForcePathStyle bool
}

// LoadConfig reads and validates the configuration. It reads only the S3_*
// variables: AWS_* variables, shared config files and instance metadata are
// never consulted.
func LoadConfig(getenv func(string) string) (Config, error) {
	config := Config{
		Endpoint:        strings.TrimSpace(getenv(EnvEndpoint)),
		Region:          strings.TrimSpace(getenv(EnvRegion)),
		Bucket:          strings.TrimSpace(getenv(EnvBucket)),
		AccessKeyID:     getenv(EnvAccessKeyID),
		SecretAccessKey: getenv(EnvSecretAccessKey),
	}
	if raw := strings.TrimSpace(getenv(EnvForcePathStyle)); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%w: %s must be true or false, got %q", ErrInvalidConfig, EnvForcePathStyle, raw)
		}
		config.ForcePathStyle = value
	}
	if err := config.Validate(); err != nil {
		return Config{}, err
	}
	return config, nil
}

// Validate checks every setting. Error messages never include the secret.
func (c Config) Validate() error {
	var problems []string
	endpoint, err := url.Parse(c.Endpoint)
	switch {
	case c.Endpoint == "":
		problems = append(problems, EnvEndpoint+" is required")
	case err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "":
		problems = append(problems, EnvEndpoint+" must be an absolute http(s) URL")
	case endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/"):
		problems = append(problems, EnvEndpoint+" must not include credentials, a path, a query or a fragment")
	}
	if c.Region == "" {
		problems = append(problems, EnvRegion+" is required")
	}
	if !bucketName.MatchString(c.Bucket) {
		problems = append(problems, EnvBucket+" must be a valid bucket name")
	}
	if c.AccessKeyID == "" {
		problems = append(problems, EnvAccessKeyID+" is required")
	}
	if c.SecretAccessKey == "" {
		problems = append(problems, EnvSecretAccessKey+" is required")
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidConfig, strings.Join(problems, "; "))
	}
	return nil
}

func (c Config) String() string {
	return fmt.Sprintf("{Endpoint:%s Region:%s Bucket:%s AccessKeyID:%s SecretAccessKey:REDACTED ForcePathStyle:%t}",
		c.Endpoint, c.Region, c.Bucket, c.AccessKeyID, c.ForcePathStyle)
}

func (c Config) GoString() string { return "objectstore.Config" + c.String() }
