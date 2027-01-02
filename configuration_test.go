package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, toml string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "httpsd.toml")

	err := os.WriteFile(path, []byte(toml), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	return path
}

const requiredKeys = `http_listen = "fd/3"
https_listen = "fd/4"
site_directory = "/site"
state_file = "/state/certificates.json"
acme_directory = "https://acme.example/directory"
`

func TestTheConfigurationHoldsWhatTheFileStates(t *testing.T) {
	t.Parallel()

	stated, err := readConfiguration(write(t, requiredKeys+`proxy_socket = "/run/backend"
immutable_extensions = [".css"]
[headers]
X-Frame-Options = "DENY"
[site_headers]
Content-Security-Policy = "default-src 'none'"
`))
	if err != nil {
		t.Fatal(err)
	}

	socket := "/run/backend"
	if expected := (&configuration{
		HTTPListen: "fd/3", HTTPSListen: "fd/4", SiteDirectory: "/site", ProxySocket: &socket,
		StateFile: "/state/certificates.json", ACMEDirectory: "https://acme.example/directory",
		ImmutableExtensions: []string{".css"},
		Headers:             map[string]string{"X-Frame-Options": "DENY"},
		SiteHeaders:         map[string]string{"Content-Security-Policy": "default-src 'none'"},
	}); !reflect.DeepEqual(stated, expected) {
		t.Errorf("The configuration is %+v and must be %+v.", stated, expected)
	}
}

func TestTheConfigurationLeavesAnUnstatedProxySocketAbsent(t *testing.T) {
	t.Parallel()

	stated, err := readConfiguration(write(t, requiredKeys))
	if err != nil {
		t.Fatal(err)
	}

	if stated.ProxySocket != nil {
		t.Errorf("The proxy socket is %q and must be absent.", *stated.ProxySocket)
	}
}

func TestTheReadStopsAtAnotherKeyAMissingKeyAndAnotherLanguage(t *testing.T) {
	t.Parallel()

	for toml, message := range map[string]string{
		requiredKeys + "http_port = 80\n":                       `unknown field "http_port"`,
		requiredKeys + "[headers]\nX-Frame-Options = 1\n":       "cannot unmarshal number",
		strings.Replace(requiredKeys, "https_listen", "#", 1):   "must state https_listen",
		strings.Replace(requiredKeys, `"/site"`, `""`, 1):       "must state site_directory",
		requiredKeys + "started = 2026-12-31T00:00:00Z\n":       "line 6",
		requiredKeys + "http_listen = \"fd/5\"\n":               "line 6",
		strings.Replace(requiredKeys, `"fd/3"`, `["fd/3"]`, 1):  "cannot unmarshal array",
		strings.Replace(requiredKeys, "state_file = ", "= ", 1): "line 4",
	} {
		_, err := readConfiguration(write(t, toml))
		if err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("The read of %q gave the error %v, which must hold %q.", toml, err, message)
		}
	}
}
