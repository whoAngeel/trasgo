package objectstore

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func validEnv() map[string]string {
	return map[string]string{
		EnvEndpoint:        "https://s3.home.example",
		EnvRegion:          "us-east-1",
		EnvBucket:          "trasgo-dev",
		EnvAccessKeyID:     "AKIDTEST",
		EnvSecretAccessKey: "super-secret-value",
		EnvForcePathStyle:  "true",
	}
}

func getenv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigValid(t *testing.T) {
	config, err := LoadConfig(getenv(validEnv()))
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	want := Config{
		Endpoint: "https://s3.home.example", Region: "us-east-1", Bucket: "trasgo-dev",
		AccessKeyID: "AKIDTEST", SecretAccessKey: "super-secret-value", ForcePathStyle: true,
	}
	if config != want {
		t.Fatalf("LoadConfig() = %#v", config)
	}

	env := validEnv()
	delete(env, EnvForcePathStyle)
	if config, err := LoadConfig(getenv(env)); err != nil || config.ForcePathStyle {
		t.Fatalf("default ForcePathStyle = %v, %v; want false", config.ForcePathStyle, err)
	}
}

func TestLoadConfigInvalid(t *testing.T) {
	cases := map[string]func(map[string]string){
		"missing endpoint":   func(e map[string]string) { delete(e, EnvEndpoint) },
		"endpoint no scheme": func(e map[string]string) { e[EnvEndpoint] = "s3.home.example" },
		"endpoint ftp":       func(e map[string]string) { e[EnvEndpoint] = "ftp://s3.home.example" },
		"endpoint with path": func(e map[string]string) { e[EnvEndpoint] = "https://s3.home.example/trasgo-dev" },
		"endpoint with userinfo": func(e map[string]string) {
			e[EnvEndpoint] = "https://user:pass@s3.home.example"
		},
		"missing region":     func(e map[string]string) { delete(e, EnvRegion) },
		"missing bucket":     func(e map[string]string) { delete(e, EnvBucket) },
		"invalid bucket":     func(e map[string]string) { e[EnvBucket] = "Trasgo_Dev" },
		"missing key id":     func(e map[string]string) { delete(e, EnvAccessKeyID) },
		"missing secret":     func(e map[string]string) { delete(e, EnvSecretAccessKey) },
		"invalid path style": func(e map[string]string) { e[EnvForcePathStyle] = "maybe" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			env := validEnv()
			mutate(env)
			_, err := LoadConfig(getenv(env))
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("LoadConfig() error = %v, want ErrInvalidConfig", err)
			}
			if strings.Contains(err.Error(), "super-secret-value") {
				t.Fatal("error message leaks the secret")
			}
		})
	}
}

// Standard AWS variables are never used as a fallback.
func TestLoadConfigIgnoresAWSEnvironment(t *testing.T) {
	_, err := LoadConfig(getenv(map[string]string{
		"AWS_ACCESS_KEY_ID":     "AKIDAWS",
		"AWS_SECRET_ACCESS_KEY": "aws-secret",
		"AWS_REGION":            "us-east-1",
		"AWS_ENDPOINT_URL":      "https://s3.amazonaws.com",
	}))
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("LoadConfig() with only AWS_* variables error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigFormattingRedactsSecret(t *testing.T) {
	config, err := LoadConfig(getenv(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(format, config); strings.Contains(out, "super-secret-value") {
			t.Fatalf("%s leaks the secret: %s", format, out)
		}
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	if _, err := New(Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("New(Config{}) error = %v, want ErrInvalidConfig", err)
	}
}
