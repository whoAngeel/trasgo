package main

import (
	"errors"
	"testing"

	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

func objectStoreEnvFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadObjectStore(t *testing.T) {
	full := map[string]string{
		"S3_ENDPOINT": "https://s3.home.example", "S3_REGION": "us-east-1", "S3_BUCKET": "trasgo-dev",
		"S3_ACCESS_KEY_ID": "AKIDTEST", "S3_SECRET_ACCESS_KEY": "secret", "S3_FORCE_PATH_STYLE": "true",
	}

	store, err := loadObjectStore(objectStoreEnvFrom(nil))
	if err != nil || store != nil {
		t.Fatalf("no S3 variables: store = %v, err = %v; want nil, nil", store, err)
	}

	store, err = loadObjectStore(objectStoreEnvFrom(full))
	if err != nil || store == nil {
		t.Fatalf("full config: store = %v, err = %v", store, err)
	}

	for _, missing := range objectStoreEnv[:5] {
		partial := map[string]string{}
		for k, v := range full {
			if k != missing {
				partial[k] = v
			}
		}
		if _, err := loadObjectStore(objectStoreEnvFrom(partial)); !errors.Is(err, objectstore.ErrInvalidConfig) {
			t.Fatalf("without %s: err = %v, want ErrInvalidConfig", missing, err)
		}
	}

	// A single variable is a partial configuration, not "disabled".
	if _, err := loadObjectStore(objectStoreEnvFrom(map[string]string{"S3_FORCE_PATH_STYLE": "true"})); !errors.Is(err, objectstore.ErrInvalidConfig) {
		t.Fatalf("only S3_FORCE_PATH_STYLE: err = %v, want ErrInvalidConfig", err)
	}
}
