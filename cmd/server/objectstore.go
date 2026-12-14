package main

import (
	"log"

	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

var objectStoreEnv = []string{
	objectstore.EnvEndpoint,
	objectstore.EnvRegion,
	objectstore.EnvBucket,
	objectstore.EnvAccessKeyID,
	objectstore.EnvSecretAccessKey,
	objectstore.EnvForcePathStyle,
}

// loadObjectStore builds the document object store from the S3_* variables.
//
// With none of them set it returns nil: jobs keep working and the document
// uploads answer 503. With only some of them set, or invalid values, it
// fails so the coordinator does not start half configured. It sends no
// request: bucket and credential problems surface on the first upload.
func loadObjectStore(getenv func(string) string) (objectstore.Store, error) {
	configured := false
	for _, name := range objectStoreEnv {
		if getenv(name) != "" {
			configured = true
			break
		}
	}
	if !configured {
		log.Printf("document storage disabled: no S3_* variables set")
		return nil, nil
	}

	config, err := objectstore.LoadConfig(getenv)
	if err != nil {
		return nil, err
	}
	store, err := objectstore.New(config)
	if err != nil {
		return nil, err
	}
	// Config.String redacts the secret.
	log.Printf("document storage: %s", config)
	return store, nil
}
