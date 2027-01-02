package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	tomltojson "varuniyer.net/TOML-to-JSON"
)

// docs/running.md states what each key means.
type configuration struct {
	ProxySocket         *string           `json:"proxy_socket"`
	Headers             map[string]string `json:"headers"`
	SiteHeaders         map[string]string `json:"site_headers"`
	HTTPListen          string            `json:"http_listen"`
	HTTPSListen         string            `json:"https_listen"`
	SiteDirectory       string            `json:"site_directory"`
	StateFile           string            `json:"state_file"`
	ACMEDirectory       string            `json:"acme_directory"`
	ImmutableExtensions []string          `json:"immutable_extensions"`
}

func readConfiguration(path string) (*configuration, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the configuration: %w", err)
	}

	converted, err := tomltojson.Convert(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	decoder := json.NewDecoder(bytes.NewReader(converted))
	decoder.DisallowUnknownFields()

	stated := new(configuration)

	err = decoder.Decode(stated)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	for _, required := range []struct{ key, value string }{
		{"http_listen", stated.HTTPListen},
		{"https_listen", stated.HTTPSListen},
		{"site_directory", stated.SiteDirectory},
		{"state_file", stated.StateFile},
		{"acme_directory", stated.ACMEDirectory},
	} {
		if required.value == "" {
			return nil, fmt.Errorf("%s must state %s", path, required.key)
		}
	}

	return stated, nil
}
