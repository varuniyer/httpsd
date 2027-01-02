package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestTheSitesRespondAsCaddyDoes runs where CADDY names a Caddy binary. testdata/Caddyfile states this server's
// sites as a Caddy configuration.
func TestTheSitesRespondAsCaddyDoes(t *testing.T) {
	t.Parallel()

	const caddyfile = "testdata/Caddyfile"

	binary := os.Getenv("CADDY")
	if binary == "" {
		t.Skip("The comparison needs CADDY.")
	}

	served := newSites(t)
	socket := filepath.Join(t.TempDir(), "backend")

	serveBackend(t, socket)

	served.proxy = proxyTo(socket)

	sitesServer := httptest.NewServer(served)
	defer sitesServer.Close()

	pending := httptest.NewServer(&pendingChallenges{keyAuthorizations: map[string]string{}})
	defer pending.Close()

	// Each port is free when Caddy binds it unless a parallel test or another process takes it in between.
	ports := make([]string, 0, 2)

	for range 2 {
		reserved, listenErr := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if listenErr != nil {
			t.Fatal(listenErr)
		}

		_, port, _ := net.SplitHostPort(reserved.Addr().String())
		ports = append(ports, port)

		_ = reserved.Close()
	}

	sitesPort, pendingPort := ports[0], ports[1]
	sitesAddress := "127.0.0.1:" + sitesPort
	sitesHost := "example.org:" + sitesPort

	content, err := os.ReadFile(caddyfile)
	if err != nil {
		t.Fatal(err)
	}

	caddyConfiguration := string(content)
	for _, replacement := range []struct {
		original, substitute string
		count                int
	}{
		{"email {$ACME_EMAIL}\n", "", 1},
		{"auto_https disable_redirects", "auto_https off", 1},
		{"bind fd/4", "bind 127.0.0.1", 3},
		{"bind fd/3", "bind 127.0.0.1", 1},
		{"\nhttp:// {", "\nhttp://:" + pendingPort + " {", 1},
		{"\n{$DOMAIN} {", "\nhttp://" + sitesHost + " {", 1},
		{
			"\n{$WEBSITE_ALIAS_DOMAINS} {",
			"\nhttp://www.example.org:" + sitesPort + ", http://example.net:" + sitesPort + " {", 1,
		},
		{
			"\nmta-sts.{$DOMAIN} {$MTA_STS_ALIAS_NAMES} {$OPENPGPKEY_NAME} {",
			"\nhttp://mta-sts.example.org:" + sitesPort + " {", 1,
		},
		{"root * /usr/share/site", "root * " + served.siteDirectory.Name(), 1},
		{"redir https://{$DOMAIN}{uri} permanent", "redir https://example.org{uri} permanent", 1},
		{"reverse_proxy unix//run/caddy-backends/mta-sts", "reverse_proxy unix/" + socket, 1},
	} {
		if strings.Count(caddyConfiguration, replacement.original) != replacement.count {
			t.Fatalf("%s must hold %q %d times.", caddyfile, replacement.original, replacement.count)
		}

		caddyConfiguration = strings.ReplaceAll(caddyConfiguration, replacement.original, replacement.substitute)
	}

	directory := t.TempDir()

	err = os.WriteFile(filepath.Join(directory, "Caddyfile"), []byte(caddyConfiguration), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	caddy := exec.CommandContext(
		t.Context(), binary, "run", "--config", filepath.Join(directory, "Caddyfile"), "--adapter", "caddyfile")

	caddy.Env = []string{"HOME=" + directory, "XDG_DATA_HOME=" + directory, "XDG_CONFIG_HOME=" + directory}

	caddy.Stderr = os.Stderr

	err = caddy.Start()
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = caddy.Process.Kill()
		_ = caddy.Wait()
	}()

	for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		connection, dialErr := new(net.Dialer).DialContext(t.Context(), "tcp", sitesAddress)
		if dialErr == nil {
			_ = connection.Close()

			break
		}

		if time.Since(start) > 20*time.Second {
			t.Fatal("Caddy must listen within 20 seconds.")
		}
	}

	// One client sends every request, so its connections stay open from one request to the next.
	client := &http.Client{
		Transport: &http.Transport{DisableCompression: true}, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// responseOverTCP sends a request to a listening server, where responseOf calls a handler in this process.
	responseOverTCP := func(server, method, host, path string, header map[string]string) recordedResponse {
		request, err := http.NewRequestWithContext(t.Context(), method, server+path, nil)
		if err != nil {
			t.Fatal(err)
		}

		request.Host = host
		for headerName, value := range header {
			request.Header.Set(headerName, value)
		}

		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}

		return read(t, response)
	}

	type comparedRequest struct {
		header             map[string]string
		method, host, path string
	}

	var requests []comparedRequest

	anHourAhead := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)

	add := func(method, host, path string, header map[string]string) {
		requests = append(requests, comparedRequest{header, method, host, path})
	}
	for _, path := range []string{
		"/", "/index.html", stylePath, scriptPath, "/picture.webp", plainPath, "/epoch.txt", "/second.txt", notesPath,
		"/notes/page.html", missingPath, "/missing.css", "/empty/",
	} {
		for _, acceptEncoding := range []string{
			"", brThenGzip, gzipThenBr, gzipCoding, "br", "identity", "zstd, deflate", "br;q=0, gzip", "br;q=0, gzip;q=0",
			"br;q=0.2, gzip;q=0.9", "gzip;q=0.5, br;q=0.5", "*",
		} {
			add(http.MethodGet, exampleName, path, map[string]string{acceptEncodingHeader: acceptEncoding})
		}
	}

	for _, path := range []string{
		"/notes", "/notes?a=b", "/index.html/more", "/../secret.txt", "/notes/../../secret.txt", "/notes/../plain.txt",
		"/%2e%2e/secret.txt", "/..%2fsecret.txt", "/STYLE.CSS", "/style.css?version=2",
	} {
		add(http.MethodGet, exampleName, path, nil)
	}

	add(http.MethodHead, exampleName, stylePath, map[string]string{acceptEncodingHeader: "br"})
	add(http.MethodHead, exampleName, missingPath, nil)
	add(http.MethodGet, exampleName, stylePath, map[string]string{rangeHeader: partRange})
	add(http.MethodGet, exampleName, stylePath, map[string]string{rangeHeader: partRange, acceptEncodingHeader: "br"})
	add(http.MethodGet, exampleName, stylePath, map[string]string{rangeHeader: "bytes=100-"})
	add(http.MethodGet, exampleName, stylePath, map[string]string{ifModifiedSince: anHourAhead})
	add(http.MethodGet, exampleName, "/epoch.txt", map[string]string{ifModifiedSince: anHourAhead})
	add(http.MethodGet, exampleName, "/epoch.txt", map[string]string{ifNoneMatch: `"0-o"`})
	add(http.MethodGet, exampleName, "/epoch.txt",
		map[string]string{rangeHeader: partRange, acceptEncodingHeader: gzipCoding})
	add(http.MethodGet, "EXAMPLE.ORG", plainPath, nil)
	add(http.MethodGet, sitesHost, plainPath, nil)

	for _, host := range []string{wwwName, "example.net", "WWW.Example.Org"} {
		add(http.MethodGet, host, "/", nil)
		add(http.MethodGet, host, "/a/b?c=d&e=f", nil)
		add(http.MethodPost, host, missingPath, nil)
	}

	add(http.MethodGet, "mta-sts.example.org", "/.well-known/mta-sts.txt", nil)
	add(http.MethodGet, "mta-sts.example.org", "/a?b=c", nil)
	add(http.MethodPost, "mta-sts.example.org", "/", nil)

	firstPending := len(requests)
	// Port 80's Location holds the name in lowercase, so each Host of these requests is in lowercase.
	for _, host := range []string{exampleName, wwwName, "mta-sts.example.org", "unknown.example:80"} {
		add(http.MethodGet, host, "/", nil)
		add(http.MethodGet, host, "/a/b?c=d&e=f", nil)
		add(http.MethodPost, host, "/.well-known/acme-challenge/token", nil)
	}

	for index, request := range requests {
		caddyURL, sitesURL := "http://"+sitesAddress, sitesServer.URL
		if index >= firstPending {
			caddyURL, sitesURL = "http://127.0.0.1:"+pendingPort, pending.URL
		}

		fromCaddy := responseOverTCP(caddyURL, request.method, request.host, request.path, request.header)
		fromSites := responseOverTCP(sitesURL, request.method, request.host, request.path, request.header)

		labelParts := []string{request.method, request.host + request.path}
		for headerName, value := range request.header {
			labelParts = append(labelParts, headerName+": "+value)
		}

		label := strings.Join(labelParts, " ")

		if fromCaddy.StatusCode != fromSites.StatusCode {
			t.Errorf("%s: Caddy responds with %d and the sites respond with %d.",
				label, fromCaddy.StatusCode, fromSites.StatusCode)
		}

		if fromCaddy.Body != fromSites.Body {
			t.Errorf("%s: Caddy sends the body %.80q and the sites send %.80q.", label, fromCaddy.Body, fromSites.Body)
		}

		for _, headerName := range []string{
			"Allow", "Cache-Control", "Content-Encoding", "Content-Length", "Content-Range", "Content-Security-Policy",
			"Content-Type", "ETag", "Last-Modified", "Location", "Referrer-Policy", "Strict-Transport-Security", "Vary",
			"X-Content-Type-Options", "X-Frame-Options", "X-Xss-Protection",
		} {
			if fromSites.StatusCode == http.StatusNotFound &&
				slices.Contains([]string{"Cache-Control", "ETag", "Last-Modified"}, headerName) {
				continue
			}

			got := strings.Join(fromSites.Header.Values(headerName), " | ")
			if want := strings.Join(fromCaddy.Header.Values(headerName), " | "); got != want {
				t.Errorf("%s: Caddy sends %s %q and the sites send %q.", label, headerName, want, got)
			}
		}
	}
}
