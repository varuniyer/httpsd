package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	exampleName          = "example.org"
	wwwName              = "www.example.org"
	acceptEncodingHeader = "Accept-Encoding"
	rangeHeader          = "Range"
	ifModifiedSince      = "If-Modified-Since"
	ifNoneMatch          = "If-None-Match"
	brThenGzip           = "br, gzip"
	gzipThenBr           = "gzip, br"
	gzipCoding           = "gzip"
	immutableCache       = "public, max-age=31536000, immutable"
	stylePath            = "/style.css"
	scriptPath           = "/script.js"
	plainPath            = "/plain.txt"
	notesPath            = "/notes/"
	missingPath          = "/missing"
	indexContent         = "the index"
	indexBrotli          = "index.html.br"
	indexGzip            = "index.html.gz"
	styleBrotli          = "style.css.br"
	scriptGzip           = "script.js.gz"
	plainContent         = "the text"
	epochGzip            = "epoch.txt.gz"
	missingPage          = "the page for a missing path"
	missingPageBrotli    = "404.html.br"
	keyAuthorization     = "token.thumbprint"
	htmlType             = "text/html; charset=utf-8"
	partRange            = "bytes=2-5"
)

// siteFiles returns the files of the test's site directory with their contents. A precompressed copy holds
// its own name, which the server sends as it is, so a test tells the copies apart by the response's body.
func siteFiles() map[string]string {
	return map[string]string{
		"index.html":        indexContent,
		indexBrotli:         indexBrotli,
		indexGzip:           indexGzip,
		"style.css":         "the style",
		styleBrotli:         styleBrotli,
		"style.css.gz":      "style.css.gz",
		"script.js":         "the script",
		scriptGzip:          scriptGzip,
		"picture.webp":      "the picture",
		"plain.txt":         plainContent,
		"epoch.txt":         "a file of the Unix epoch",
		epochGzip:           epochGzip,
		"second.txt":        "a file of the second after the Unix epoch",
		"404.html":          missingPage,
		missingPageBrotli:   missingPageBrotli,
		"notes/index.html":  "the notes",
		"notes/page.html":   "a page of the notes",
		"empty/placeholder": "a directory without an index",
	}
}

// newSites returns the sites of example.org over a new site directory, beside which the file secret.txt lies,
// with the headers and extensions of httpsd.toml.
func newSites(t *testing.T) *sites {
	t.Helper()

	directory := filepath.Join(t.TempDir(), "site")
	for filePath, content := range siteFiles() {
		err := os.MkdirAll(filepath.Dir(filepath.Join(directory, filePath)), 0o750)
		if err != nil {
			t.Fatal(err)
		}

		err = os.WriteFile(filepath.Join(directory, filePath), []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	for filePath, seconds := range map[string]int64{"epoch.txt": 0, epochGzip: 0, "second.txt": 1} {
		err := os.Chtimes(filepath.Join(directory, filePath), time.Time{}, time.Unix(seconds, 0))
		if err != nil {
			t.Fatal(err)
		}
	}

	err := os.WriteFile(filepath.Join(directory, "..", "secret.txt"), []byte("the secret"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Symlink("../secret.txt", filepath.Join(directory, "link.txt"))
	if err != nil {
		t.Fatal(err)
	}

	siteDirectory, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = siteDirectory.Close() })

	stated, err := readConfiguration("httpsd.toml")
	if err != nil {
		t.Fatal(err)
	}

	return &sites{
		primaryName: exampleName, aliasNames: []string{wwwName, "example.net"},
		proxiedNames: []string{"mta-sts.example.org"}, siteDirectory: siteDirectory,
		headers: stated.Headers, siteHeaders: stated.SiteHeaders, immutableExtensions: stated.ImmutableExtensions,
	}
}

// A recordedResponse holds the status, the header lines, and the body of a response that a test has read whole.
type recordedResponse struct {
	Header     http.Header
	Body       string
	StatusCode int
}

// read returns the response with its body read and closed.
func read(t *testing.T, response *http.Response) recordedResponse {
	t.Helper()

	content, err := io.ReadAll(response.Body)
	// The content is read, so a failed close changes nothing.
	_ = response.Body.Close()

	if err != nil {
		t.Fatal(err)
	}

	return recordedResponse{Header: response.Header, Body: string(content), StatusCode: response.StatusCode}
}

func responseOf(t *testing.T, handler http.Handler, method, url string, header map[string]string) recordedResponse {
	t.Helper()

	request := httptest.NewRequestWithContext(t.Context(), method, url, nil)
	for headerName, value := range header {
		request.Header.Set(headerName, value)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	return read(t, recorder.Result())
}

// serveBackend starts the server of a test's proxy socket and returns it. Its response states what the proxy sent it.
func serveBackend(t *testing.T, socket string) *http.Server {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}

	backend := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(responseWriter http.ResponseWriter, request *http.Request) {
			responseWriter.Header().Set("Content-Type", "text/plain")
			// A proxy that left gets no response.
			_, _ = io.WriteString(responseWriter, request.Method+" "+request.Host+" "+request.URL.RequestURI()+" "+
				request.Header.Get("X-Forwarded-Proto"))
		}),
	}

	go func() { _ = backend.Serve(listener) }()

	return backend
}

func requireHeaders(t *testing.T, headers map[string]string, response recordedResponse) {
	t.Helper()

	for headerName, value := range headers {
		if got := response.Header.Get(headerName); got != value {
			t.Errorf("%s is %q and must be %q.", headerName, got, value)
		}
	}
}

func TestThePrimaryNameServesThePrecompressedCopyThatTheRequestAccepts(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	for _, test := range []struct{ path, acceptEncoding, coding, content, contentType string }{
		{"/", brThenGzip, "br", indexBrotli, htmlType},
		{"/", gzipThenBr, "br", indexBrotli, htmlType},
		{"/", "gzip, deflate", gzipCoding, indexGzip, htmlType},
		{"/", "", "", indexContent, htmlType},
		{"/", "identity", "", indexContent, htmlType},
		{"/", "deflate, zstd", "", indexContent, htmlType},
		{"/", "br;q=0, gzip", gzipCoding, indexGzip, htmlType},
		{"/", "br;q=0, gzip;q=0", "", indexContent, htmlType},
		{"/", "BR; Q=0.0 , GZIP ; q=0.000", "", indexContent, htmlType},
		{"/", "br;q=0.2, gzip;q=0.9", gzipCoding, indexGzip, htmlType},
		{"/", "gzip;q=0.5, br;q=0.5", "br", indexBrotli, htmlType},
		{"/", "br;q=nonsense, gzip", gzipCoding, indexGzip, htmlType},
		{"/index.html", "br", "br", indexBrotli, htmlType},
		{stylePath, gzipThenBr, "br", styleBrotli, "text/css; charset=utf-8"},
		{scriptPath, brThenGzip, gzipCoding, scriptGzip, "text/javascript; charset=utf-8"},
		{scriptPath, "br", "", "the script", "text/javascript; charset=utf-8"},
		{plainPath, brThenGzip, "", plainContent, "text/plain; charset=utf-8"},
		{notesPath, "br", "", "the notes", htmlType},
	} {
		response := responseOf(t, served, http.MethodGet, "https://example.org"+test.path,
			map[string]string{acceptEncodingHeader: test.acceptEncoding})
		if response.StatusCode != http.StatusOK || response.Header.Get("Content-Encoding") != test.coding ||
			response.Body != test.content {
			t.Errorf(
				"%s under Accept-Encoding %q responded with %d and the coding %q, "+
					"and must respond with 200, the coding %q, and the content %q.",
				test.path, test.acceptEncoding, response.StatusCode, response.Header.Get("Content-Encoding"), test.coding,
				test.content)
		}

		if got := response.Header.Get("Content-Type"); got != test.contentType {
			t.Errorf("%s under Accept-Encoding %q has the Content-Type %q and must have %q.",
				test.path, test.acceptEncoding, got, test.contentType)
		}

		if got := response.Header.Get("Vary"); got != acceptEncodingHeader {
			t.Errorf("%s has the Vary line %q and must have Accept-Encoding.", test.path, got)
		}

		if got := response.Header.Get("Content-Length"); got != strconv.Itoa(len(test.content)) {
			t.Errorf("%s under Accept-Encoding %q states the length %s for %d bytes.",
				test.path, test.acceptEncoding, got, len(test.content))
		}
	}
}

func TestThePrimaryNameSendsItsHeaders(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	// The test states the Cache-Control value itself, as an expectation apart from the server's code.
	for path, cacheControl := range map[string]string{
		"/":             "",
		plainPath:       "",
		stylePath:       immutableCache,
		scriptPath:      immutableCache,
		"/picture.webp": immutableCache,
		"/missing.css":  "",
	} {
		response := responseOf(t, served, http.MethodGet, "https://example.org"+path, nil)
		requireHeaders(t, served.headers, response)
		requireHeaders(t, served.siteHeaders, response)

		if got := response.Header.Get("Cache-Control"); got != cacheControl {
			t.Errorf("%s has the Cache-Control %q and must have %q.", path, got, cacheControl)
		}
	}
}

func TestThePrimaryNameRespondsToRangesAndConditionalRequestsWithTheChosenCopy(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	whole := responseOf(t, served, http.MethodGet, "https://example.org/style.css",
		map[string]string{acceptEncodingHeader: "br"})
	plain := responseOf(t, served, http.MethodGet, "https://example.org/style.css", nil)

	tag := whole.Header.Get("ETag")
	if tag == "" || tag == plain.Header.Get("ETag") {
		t.Fatalf("The br copy has the validator %q and the file %q, and the two must differ.", tag, plain.Header.Get("ETag"))
	}

	if got := whole.Header.Get("Content-Length"); got != "12" {
		t.Errorf("The br copy of 12 bytes states the length %q.", got)
	}

	part := responseOf(t, served, http.MethodGet, "https://example.org/style.css",
		map[string]string{acceptEncodingHeader: "br", rangeHeader: "bytes=6-8"})
	if part.StatusCode != http.StatusPartialContent || part.Body != "css" ||
		part.Header.Get("Content-Range") != "bytes 6-8/12" || part.Header.Get("Content-Encoding") != "br" {
		t.Errorf("A range of the br copy responded with %d and the Content-Range %q.",
			part.StatusCode, part.Header.Get("Content-Range"))
	}

	for headerName, value := range map[string]string{
		ifNoneMatch: tag, ifModifiedSince: whole.Header.Get("Last-Modified"),
	} {
		response := responseOf(t, served, http.MethodGet, "https://example.org/style.css",
			map[string]string{acceptEncodingHeader: "br", headerName: value})
		if response.StatusCode != http.StatusNotModified {
			t.Errorf("A request with %s: %s responded with %d and must respond with 304.",
				headerName, value, response.StatusCode)
		}
	}
	// The br copy's validator names another copy than the file, so the file comes whole.
	file := responseOf(t, served, http.MethodGet, "https://example.org/style.css", map[string]string{ifNoneMatch: tag})
	if file.StatusCode != http.StatusOK || file.Body != "the style" {
		t.Errorf("A request for the file under the br copy's validator responded with %d.", file.StatusCode)
	}
	// A file whose time is the Unix epoch or the second after it comes whole under every validator of a request.
	for _, path := range []string{"/epoch.txt", "/second.txt"} {
		for _, header := range []map[string]string{
			nil, {acceptEncodingHeader: gzipCoding}, {ifNoneMatch: `"0-o"`},
			{ifModifiedSince: "Thu, 01 Jan 1970 00:00:00 GMT"},
		} {
			response := responseOf(t, served, http.MethodGet, "https://example.org"+path, header)
			if response.StatusCode != http.StatusOK || response.Header.Get("ETag") != "" ||
				response.Header.Get("Last-Modified") != "" {
				t.Errorf(
					"%s under %v responded with %d and the validators %q and %q, "+
						"and must respond with 200 and empty validator lines.",
					path, header, response.StatusCode, response.Header.Get("ETag"), response.Header.Get("Last-Modified"))
			}
		}
	}

	head := responseOf(t, served, http.MethodHead, "https://example.org/style.css", nil)
	if head.StatusCode != http.StatusOK || head.Header.Get("Content-Length") != "9" {
		t.Errorf("HEAD responded with %d and the length %q.", head.StatusCode, head.Header.Get("Content-Length"))
	}

	post := responseOf(t, served, http.MethodPost, "https://example.org/style.css", nil)
	if post.StatusCode != http.StatusMethodNotAllowed || post.Header.Get("Allow") != "GET, HEAD" {
		t.Errorf("POST responded with %d and the Allow line %q.", post.StatusCode, post.Header.Get("Allow"))
	}
}

func TestThePrimaryNameRespondsToAMissingPathWithThe404Page(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	for _, test := range []struct{ path, acceptEncoding, coding, content string }{
		{missingPath, "", "", missingPage},
		{"/missing.html", brThenGzip, "br", missingPageBrotli},
		{missingPath, gzipCoding, "", missingPage},
		{"/empty/", "", "", missingPage},
		{"/index.html/more", "", "", missingPage},
		{"/notes/missing", "", "", missingPage},
		// Each of these paths names secret.txt, the file beside the site directory.
		{"/../secret.txt", "", "", missingPage},
		{"/notes/../../secret.txt", "", "", missingPage},
		{"/%2e%2e/secret.txt", "", "", missingPage},
		{"/..%2fsecret.txt", "", "", missingPage},
		{"/link.txt", "", "", missingPage},
		{"//" + filepath.Join(served.siteDirectory.Name(), "..", "secret.txt"), "", "", missingPage},
		// The path names the notes directory behind two slashes, which a Location would read as a host.
		{"//notes", "", "", missingPage},
	} {
		response := responseOf(t, served, http.MethodGet, "https://example.org"+test.path,
			map[string]string{acceptEncodingHeader: test.acceptEncoding, rangeHeader: "bytes=0-2"})
		if response.StatusCode != http.StatusNotFound || response.Header.Get("Content-Encoding") != test.coding ||
			response.Body != test.content {
			t.Errorf("%s responded with %d and the coding %q, and must respond with 404, the coding %q, and the content %q.",
				test.path, response.StatusCode, response.Header.Get("Content-Encoding"), test.coding, test.content)
		}

		if got := response.Header.Get("Content-Type"); got != htmlType {
			t.Errorf("%s has the Content-Type %q.", test.path, got)
		}

		requireHeaders(t, served.headers, response)
	}
	// A path inside the site directory may hold "..".
	inside := responseOf(t, served, http.MethodGet, "https://example.org/notes/../plain.txt", nil)
	if inside.StatusCode != http.StatusOK || inside.Body != plainContent {
		t.Errorf("/notes/../plain.txt responded with %d.", inside.StatusCode)
	}

	for path, location := range map[string]string{
		"/notes": notesPath, "/notes?a=b": "/notes/?a=b", "/.//notes": notesPath, "/.": "/",
	} {
		response := responseOf(t, served, http.MethodGet, "https://example.org"+path, nil)
		if response.StatusCode != http.StatusPermanentRedirect || response.Header.Get("Location") != location {
			t.Errorf("%s responded with %d and the Location %q, and must respond with 308 and %q.",
				path, response.StatusCode, response.Header.Get("Location"), location)
		}
	}
}

func TestAnAliasNameRedirectsToThePrimaryName(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	for url, location := range map[string]string{
		"https://www.example.org/":                "https://example.org/",
		"https://WWW.Example.Org:443/a/b?c=d&e=f": "https://example.org/a/b?c=d&e=f",
		"https://example.net/missing":             "https://example.org/missing",
	} {
		response := responseOf(t, served, http.MethodGet, url, nil)
		if response.StatusCode != http.StatusMovedPermanently || response.Header.Get("Location") != location {
			t.Errorf("%s responded with %d and the Location %q, and must respond with 301 and %q.",
				url, response.StatusCode, response.Header.Get("Location"), location)
		}

		requireHeaders(t, served.headers, response)

		for headerName := range served.siteHeaders {
			if got := response.Header.Get(headerName); got != "" {
				t.Errorf("%s has the %s line %q, which the primary name alone sends.", url, headerName, got)
			}
		}
	}
}

func TestANameThatAFlagStatesInCapitalsTakesItsRequests(t *testing.T) {
	t.Parallel()

	served := newSites(t)

	served.aliasNames = namesOf("WWW.Example.Org,,Example.NET")
	for _, url := range []string{"https://www.example.org/", "https://Example.Net/a"} {
		if response := responseOf(t, served, http.MethodGet, url, nil); response.StatusCode != http.StatusMovedPermanently {
			t.Errorf("%s responded with %d and must respond with 301.", url, response.StatusCode)
		}
	}

	if len(served.aliasNames) != 2 {
		t.Errorf("The list holds the names %q and must hold two.", served.aliasNames)
	}
}

func TestAnUnknownNameGetsTheStatus421(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	for _, url := range []string{
		"https://unknown.example/", "https://203.0.113.7/", "https://example.org.evil.example/plain.txt",
	} {
		if response := responseOf(t, served, http.MethodGet, url, nil); response.StatusCode != http.StatusMisdirectedRequest {
			t.Errorf("%s responded with %d and must respond with 421.", url, response.StatusCode)
		}
	}
}

func TestPort80RespondsToAPendingChallengeAndRedirectsTheRest(t *testing.T) {
	t.Parallel()

	pending := &pendingChallenges{keyAuthorizations: map[string]string{}}
	redirected := func(url, location string) {
		t.Helper()

		response := responseOf(t, pending, http.MethodGet, url, nil)
		if response.StatusCode != http.StatusPermanentRedirect || response.Header.Get("Location") != location {
			t.Errorf("%s responded with %d and the Location %q, and must respond with 308 and %q.",
				url, response.StatusCode, response.Header.Get("Location"), location)
		}
	}
	redirected("http://example.org/", "https://example.org/")
	redirected("http://Unknown.Example:80/a/b?c=d", "https://unknown.example/a/b?c=d")
	redirected(
		"http://example.org/.well-known/acme-challenge/token", "https://example.org/.well-known/acme-challenge/token")

	_, _, err := pending.present(t.Context(), exampleName, map[string]string{"dns-01": keyAuthorization})
	if err == nil {
		t.Error("A challenge that offers dns-01 alone must fail.")
	}

	presented, remove, err := pending.present(t.Context(), exampleName, map[string]string{
		"http-01": keyAuthorization, "dns-01": "other.thumbprint", "tls-alpn-01": "third.thumbprint",
	})
	if err != nil || presented != "http-01" {
		t.Fatalf("present returned %q and %v.", presented, err)
	}

	challenge := responseOf(t, pending, http.MethodGet, "http://example.org/.well-known/acme-challenge/token", nil)
	if challenge.StatusCode != http.StatusOK || challenge.Body != keyAuthorization {
		t.Errorf("The pending challenge's path responded with %d.", challenge.StatusCode)
	}

	redirected(
		"http://example.org/.well-known/acme-challenge/other", "https://example.org/.well-known/acme-challenge/other")
	remove()
	redirected(
		"http://example.org/.well-known/acme-challenge/token", "https://example.org/.well-known/acme-challenge/token")
}

func TestAProxiedNameReachesTheUnixSocket(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	socket := filepath.Join(t.TempDir(), "backend")

	backend := serveBackend(t, socket)
	served.proxy = proxyTo(socket)

	response := responseOf(t, served, http.MethodGet, "https://mta-sts.example.org/.well-known/mta-sts.txt?a=b", nil)
	if response.StatusCode != http.StatusOK ||
		response.Body != "GET mta-sts.example.org /.well-known/mta-sts.txt?a=b https" {
		t.Errorf("The proxied name responded with %d and %q.", response.StatusCode, response.Body)
	}

	requireHeaders(t, served.headers, response)

	_ = backend.Close()

	refused := responseOf(t, served, http.MethodGet, "https://mta-sts.example.org/", nil)
	if refused.StatusCode != http.StatusBadGateway {
		t.Errorf("The proxied name responded with %d without its socket's server, and must respond with 502.",
			refused.StatusCode)
	} else {
		requireHeaders(t, served.headers, refused)
	}
}

func TestTheServerOffersHTTP11Alone(t *testing.T) {
	t.Parallel()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{exampleName},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}

	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	server := newServer(newSites(t))

	server.TLSConfig = &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return &tls.Certificate{Certificate: [][]byte{certificate}, PrivateKey: key}, nil
	}}

	go func() { _ = server.ServeTLS(listener, "", "") }()

	defer func() { _ = server.Close() }()

	roots := x509.NewCertPool()

	parsed, err := x509.ParseCertificate(certificate)
	if err != nil {
		t.Fatal(err)
	}

	roots.AddCert(parsed)

	// handshake returns the protocol that the server chooses for a client that offers the protocols.
	handshake := func(protocols ...string) (string, error) {
		plain, dialErr := new(net.Dialer).DialContext(t.Context(), "tcp", listener.Addr().String())
		if dialErr != nil {
			return "", fmt.Errorf("connect to the server: %w", dialErr)
		}

		connection := tls.Client(plain, &tls.Config{RootCAs: roots, ServerName: exampleName, NextProtos: protocols})

		defer func() { _ = connection.Close() }()

		handshakeErr := connection.HandshakeContext(t.Context())
		if handshakeErr != nil {
			return "", fmt.Errorf("handshake with the server: %w", handshakeErr)
		}

		return connection.ConnectionState().NegotiatedProtocol, nil
	}

	chosen, err := handshake("h2", "http/1.1")
	if err != nil {
		t.Fatal(err)
	}

	if chosen != "http/1.1" {
		t.Errorf("The server chose the protocol %q for a client that offers h2 and http/1.1.", chosen)
	}

	chosen, err = handshake("h2")
	if err == nil {
		t.Errorf("The server chose the protocol %q for a client that offers h2 alone, and must refuse the handshake.", chosen)
	}

	request, err := http.NewRequestWithContext(
		t.Context(), http.MethodGet, "https://"+listener.Addr().String()+plainPath, nil)
	if err != nil {
		t.Fatal(err)
	}

	response, err := (&http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: exampleName}, ForceAttemptHTTP2: true,
	}}).Do(request)
	if err != nil {
		t.Fatal(err)
	}

	if read(t, response).Body == "" || response.Proto != "HTTP/1.1" || response.Request.Host == "" {
		t.Errorf("A client that prefers HTTP/2 got %s.", response.Proto)
	}
}

func TestAListeningSocketIsATCPAddressOrAnInheritedDescriptor(t *testing.T) {
	t.Parallel()

	for _, refused := range []string{"127.0.0.1", "127.0.0.1:port", "fd/", "fd/x", "fd/-1", "fd/99999"} {
		listener, err := listenOrInherit(t.Context(), refused)
		if err == nil {
			_ = listener.Close()

			t.Errorf("listenOrInherit accepted %q.", refused)
		}
	}

	listener, err := listenOrInherit(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	address, isTCP := listener.Addr().(*net.TCPAddr)
	if !isTCP || !address.IP.IsLoopback() || address.Port == 0 {
		t.Errorf("The listener of 127.0.0.1:0 has the address %s.", listener.Addr())
	}

	tcpListener, isTCP := listener.(*net.TCPListener)
	if !isTCP {
		t.Fatalf("The listener of 127.0.0.1:0 has the type %T.", listener)
	}

	file, err := tcpListener.File()
	if err != nil {
		t.Fatal(err)
	}

	_ = listener.Close()
	// listenOrInherit closes the descriptor that it is given, so it gets a duplicate of the file's.
	duplicate, err := unix.Dup(int(file.Fd()))
	_ = file.Close()

	if err != nil {
		t.Fatal(err)
	}

	taken, err := listenOrInherit(t.Context(), "fd/"+strconv.Itoa(duplicate))
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = taken.Close() }()

	if taken.Addr().String() != listener.Addr().String() {
		t.Errorf("The inherited listener has the address %s.", taken.Addr())
	}
}

func TestAFileLastsPastTheWriteTimeoutWhileItsClientReads(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	// The file exceeds what the two sockets of a loopback connection buffer, so the server's writes wait for the client.
	const size, timeout = 32 << 20, time.Second

	file, err := served.siteDirectory.Create("large.bin")
	if err != nil {
		t.Fatal(err)
	}

	err = file.Truncate(size)
	if err != nil {
		t.Fatal(err)
	}

	_ = file.Close()

	server := httptest.NewUnstartedServer(nil)
	server.Config = newServer(served)
	server.Config.WriteTimeout = timeout

	server.Start()
	defer server.Close()

	received := func(stall, pause time.Duration) int64 {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/large.bin", nil)
		if err != nil {
			t.Fatal(err)
		}

		request.Host = exampleName

		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}

		defer func() { _ = response.Body.Close() }()

		time.Sleep(stall)

		var total int64

		for {
			time.Sleep(pause)

			count, copyErr := io.CopyN(io.Discard, response.Body, 1<<20)

			total += count
			if copyErr != nil {
				return total
			}
		}
	}
	// The 32 pauses together outlast three timeouts.
	if total := received(0, timeout/10); total != size {
		t.Errorf("A client that kept reading received %d bytes of %d.", total, size)
	}

	if total := received(3*timeout, 0); total == size {
		t.Error("A client that read nothing for three times the timeout received the whole file.")
	}
}
