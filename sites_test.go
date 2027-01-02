package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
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

// siteFiles are the files of the test's site directory with their contents. A precompressed copy holds
// its own name, which the server sends as it is, so a test tells the copies apart by the response's body.
var siteFiles = map[string]string{
	"index.html":        "the index",
	"index.html.br":     "index.html.br",
	"index.html.gz":     "index.html.gz",
	"style.css":         "the style",
	"style.css.br":      "style.css.br",
	"style.css.gz":      "style.css.gz",
	"script.js":         "the script",
	"script.js.gz":      "script.js.gz",
	"picture.webp":      "the picture",
	"plain.txt":         "the text",
	"epoch.txt":         "a file of the Unix epoch",
	"epoch.txt.gz":      "epoch.txt.gz",
	"second.txt":        "a file of the second after the Unix epoch",
	"404.html":          "the page for a missing path",
	"404.html.br":       "404.html.br",
	"notes/index.html":  "the notes",
	"notes/page.html":   "a page of the notes",
	"empty/placeholder": "a directory without an index",
}

// newSites returns the sites of example.org over a new site directory, beside which the file secret.txt lies,
// with the headers and extensions of httpsd.toml.
func newSites(t *testing.T) *sites {
	directory := filepath.Join(t.TempDir(), "site")
	for filePath, content := range siteFiles {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(directory, filePath)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, filePath), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for filePath, seconds := range map[string]int64{"epoch.txt": 0, "epoch.txt.gz": 0, "second.txt": 1} {
		if err := os.Chtimes(filepath.Join(directory, filePath), time.Time{}, time.Unix(seconds, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(directory, "..", "secret.txt"), []byte("the secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../secret.txt", filepath.Join(directory, "link.txt")); err != nil {
		t.Fatal(err)
	}

	siteDirectory, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { siteDirectory.Close() })
	stated, err := readConfiguration("httpsd.toml")
	if err != nil {
		t.Fatal(err)
	}

	return &sites{
		primaryName: "example.org", aliasNames: []string{"www.example.org", "example.net"}, proxiedNames: []string{"mta-sts.example.org"}, siteDirectory: siteDirectory,
		headers: stated.Headers, siteHeaders: stated.SiteHeaders, immutableExtensions: stated.ImmutableExtensions,
	}
}

func responseOf(handler http.Handler, method, url string, header map[string]string) *http.Response {
	request := httptest.NewRequest(method, url, nil)
	for headerName, value := range header {
		request.Header.Set(headerName, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Result()
}

func body(t *testing.T, response *http.Response) string {
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// backendHandler is the server of a test's proxy socket. Its response states what the proxy sent it.
var backendHandler = http.HandlerFunc(func(responseWriter http.ResponseWriter, request *http.Request) {
	responseWriter.Header().Set("Content-Type", "text/plain")
	io.WriteString(responseWriter, request.Method+" "+request.Host+" "+request.URL.RequestURI()+" "+request.Header.Get("X-Forwarded-Proto"))
})

func requireHeaders(t *testing.T, headers map[string]string, response *http.Response) {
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
		{"/", "br, gzip", "br", "index.html.br", "text/html; charset=utf-8"},
		{"/", "gzip, br", "br", "index.html.br", "text/html; charset=utf-8"},
		{"/", "gzip, deflate", "gzip", "index.html.gz", "text/html; charset=utf-8"},
		{"/", "", "", "the index", "text/html; charset=utf-8"},
		{"/", "identity", "", "the index", "text/html; charset=utf-8"},
		{"/", "deflate, zstd", "", "the index", "text/html; charset=utf-8"},
		{"/", "br;q=0, gzip", "gzip", "index.html.gz", "text/html; charset=utf-8"},
		{"/", "br;q=0, gzip;q=0", "", "the index", "text/html; charset=utf-8"},
		{"/", "BR; Q=0.0 , GZIP ; q=0.000", "", "the index", "text/html; charset=utf-8"},
		{"/", "br;q=0.2, gzip;q=0.9", "gzip", "index.html.gz", "text/html; charset=utf-8"},
		{"/", "gzip;q=0.5, br;q=0.5", "br", "index.html.br", "text/html; charset=utf-8"},
		{"/", "br;q=nonsense, gzip", "gzip", "index.html.gz", "text/html; charset=utf-8"},
		{"/index.html", "br", "br", "index.html.br", "text/html; charset=utf-8"},
		{"/style.css", "gzip, br", "br", "style.css.br", "text/css; charset=utf-8"},
		{"/script.js", "br, gzip", "gzip", "script.js.gz", "text/javascript; charset=utf-8"},
		{"/script.js", "br", "", "the script", "text/javascript; charset=utf-8"},
		{"/plain.txt", "br, gzip", "", "the text", "text/plain; charset=utf-8"},
		{"/notes/", "br", "", "the notes", "text/html; charset=utf-8"},
	} {
		response := responseOf(served, http.MethodGet, "https://example.org"+test.path, map[string]string{"Accept-Encoding": test.acceptEncoding})
		if response.StatusCode != http.StatusOK || response.Header.Get("Content-Encoding") != test.coding || body(t, response) != test.content {
			t.Errorf("%s under Accept-Encoding %q responded with %d and the coding %q, and must respond with 200, the coding %q, and the content %q.",
				test.path, test.acceptEncoding, response.StatusCode, response.Header.Get("Content-Encoding"), test.coding, test.content)
		}

		if got := response.Header.Get("Content-Type"); got != test.contentType {
			t.Errorf("%s under Accept-Encoding %q has the Content-Type %q and must have %q.", test.path, test.acceptEncoding, got, test.contentType)
		}
		if got := response.Header.Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("%s has the Vary line %q and must have Accept-Encoding.", test.path, got)
		}

		if got := response.Header.Get("Content-Length"); got != strconv.Itoa(len(test.content)) {
			t.Errorf("%s under Accept-Encoding %q states the length %s for %d bytes.", test.path, test.acceptEncoding, got, len(test.content))
		}
	}
}

func TestThePrimaryNameSendsItsHeaders(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	// The test states the Cache-Control value itself, as an expectation apart from the server's code.
	for path, cacheControl := range map[string]string{
		"/":             "",
		"/plain.txt":    "",
		"/style.css":    "public, max-age=31536000, immutable",
		"/script.js":    "public, max-age=31536000, immutable",
		"/picture.webp": "public, max-age=31536000, immutable",
		"/missing.css":  "",
	} {
		response := responseOf(served, http.MethodGet, "https://example.org"+path, nil)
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
	whole := responseOf(served, http.MethodGet, "https://example.org/style.css", map[string]string{"Accept-Encoding": "br"})
	plain := responseOf(served, http.MethodGet, "https://example.org/style.css", nil)
	tag := whole.Header.Get("Etag")
	if tag == "" || tag == plain.Header.Get("Etag") {
		t.Fatalf("The br copy has the validator %q and the file %q, and the two must differ.", tag, plain.Header.Get("Etag"))
	}

	if got := whole.Header.Get("Content-Length"); got != "12" {
		t.Errorf("The br copy of 12 bytes states the length %q.", got)
	}
	part := responseOf(served, http.MethodGet, "https://example.org/style.css", map[string]string{"Accept-Encoding": "br", "Range": "bytes=6-8"})
	if part.StatusCode != http.StatusPartialContent || body(t, part) != "css" || part.Header.Get("Content-Range") != "bytes 6-8/12" || part.Header.Get("Content-Encoding") != "br" {
		t.Errorf("A range of the br copy responded with %d and the Content-Range %q.", part.StatusCode, part.Header.Get("Content-Range"))
	}
	for headerName, value := range map[string]string{"If-None-Match": tag, "If-Modified-Since": whole.Header.Get("Last-Modified")} {
		if response := responseOf(served, http.MethodGet, "https://example.org/style.css", map[string]string{"Accept-Encoding": "br", headerName: value}); response.StatusCode != http.StatusNotModified {
			t.Errorf("A request with %s: %s responded with %d and must respond with 304.", headerName, value, response.StatusCode)
		}
	}
	// The br copy's validator names another copy than the file, so the file comes whole.
	if response := responseOf(served, http.MethodGet, "https://example.org/style.css", map[string]string{"If-None-Match": tag}); response.StatusCode != http.StatusOK || body(t, response) != "the style" {
		t.Errorf("A request for the file under the br copy's validator responded with %d.", response.StatusCode)
	}
	// A file whose time is the Unix epoch or the second after it comes whole under every validator of a request.
	for _, path := range []string{"/epoch.txt", "/second.txt"} {
		for _, header := range []map[string]string{nil, {"Accept-Encoding": "gzip"}, {"If-None-Match": `"0-o"`}, {"If-Modified-Since": "Thu, 01 Jan 1970 00:00:00 GMT"}} {
			response := responseOf(served, http.MethodGet, "https://example.org"+path, header)
			if response.StatusCode != http.StatusOK || response.Header.Get("Etag") != "" || response.Header.Get("Last-Modified") != "" {
				t.Errorf("%s under %v responded with %d and the validators %q and %q, and must respond with 200 and empty validator lines.", path, header, response.StatusCode, response.Header.Get("Etag"), response.Header.Get("Last-Modified"))
			}
		}
	}
	if response := responseOf(served, http.MethodHead, "https://example.org/style.css", nil); response.StatusCode != http.StatusOK || response.Header.Get("Content-Length") != "9" {
		t.Errorf("HEAD responded with %d and the length %q.", response.StatusCode, response.Header.Get("Content-Length"))
	}
	if response := responseOf(served, http.MethodPost, "https://example.org/style.css", nil); response.StatusCode != http.StatusMethodNotAllowed || response.Header.Get("Allow") != "GET, HEAD" {
		t.Errorf("POST responded with %d and the Allow line %q.", response.StatusCode, response.Header.Get("Allow"))
	}
}

func TestThePrimaryNameRespondsToAMissingPathWithThe404Page(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	for _, test := range []struct{ path, acceptEncoding, coding, content string }{
		{"/missing", "", "", "the page for a missing path"},
		{"/missing.html", "br, gzip", "br", "404.html.br"},
		{"/missing", "gzip", "", "the page for a missing path"},
		{"/empty/", "", "", "the page for a missing path"},
		{"/index.html/more", "", "", "the page for a missing path"},
		{"/notes/missing", "", "", "the page for a missing path"},
		// Each of these paths names secret.txt, the file beside the site directory.
		{"/../secret.txt", "", "", "the page for a missing path"},
		{"/notes/../../secret.txt", "", "", "the page for a missing path"},
		{"/%2e%2e/secret.txt", "", "", "the page for a missing path"},
		{"/..%2fsecret.txt", "", "", "the page for a missing path"},
		{"/link.txt", "", "", "the page for a missing path"},
		{"//" + filepath.Join(served.siteDirectory.Name(), "..", "secret.txt"), "", "", "the page for a missing path"},
	} {
		response := responseOf(served, http.MethodGet, "https://example.org"+test.path, map[string]string{"Accept-Encoding": test.acceptEncoding, "Range": "bytes=0-2"})
		if response.StatusCode != http.StatusNotFound || response.Header.Get("Content-Encoding") != test.coding || body(t, response) != test.content {
			t.Errorf("%s responded with %d and the coding %q, and must respond with 404, the coding %q, and the content %q.", test.path, response.StatusCode, response.Header.Get("Content-Encoding"), test.coding, test.content)
		}
		if got := response.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("%s has the Content-Type %q.", test.path, got)
		}

		requireHeaders(t, served.headers, response)
	}
	// A path inside the site directory may hold "..".
	if response := responseOf(served, http.MethodGet, "https://example.org/notes/../plain.txt", nil); response.StatusCode != http.StatusOK || body(t, response) != "the text" {
		t.Errorf("/notes/../plain.txt responded with %d.", response.StatusCode)
	}
	for path, location := range map[string]string{"/notes": "/notes/", "/notes?a=b": "/notes/?a=b"} {
		if response := responseOf(served, http.MethodGet, "https://example.org"+path, nil); response.StatusCode != http.StatusPermanentRedirect || response.Header.Get("Location") != location {
			t.Errorf("%s responded with %d and the Location %q, and must respond with 308 and %q.", path, response.StatusCode, response.Header.Get("Location"), location)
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
		response := responseOf(served, http.MethodGet, url, nil)
		if response.StatusCode != http.StatusMovedPermanently || response.Header.Get("Location") != location {
			t.Errorf("%s responded with %d and the Location %q, and must respond with 301 and %q.", url, response.StatusCode, response.Header.Get("Location"), location)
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
		if response := responseOf(served, http.MethodGet, url, nil); response.StatusCode != http.StatusMovedPermanently {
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
	for _, url := range []string{"https://unknown.example/", "https://203.0.113.7/", "https://example.org.evil.example/plain.txt"} {
		if response := responseOf(served, http.MethodGet, url, nil); response.StatusCode != http.StatusMisdirectedRequest {
			t.Errorf("%s responded with %d and must respond with 421.", url, response.StatusCode)
		}
	}
}

func TestPort80RespondsToAPendingChallengeAndRedirectsTheRest(t *testing.T) {
	t.Parallel()

	pending := &pendingChallenges{keyAuthorizations: map[string]string{}}
	redirected := func(url, location string) {
		t.Helper()
		if response := responseOf(pending, http.MethodGet, url, nil); response.StatusCode != http.StatusPermanentRedirect || response.Header.Get("Location") != location {
			t.Errorf("%s responded with %d and the Location %q, and must respond with 308 and %q.", url, response.StatusCode, response.Header.Get("Location"), location)
		}
	}
	redirected("http://example.org/", "https://example.org/")
	redirected("http://Unknown.Example:80/a/b?c=d", "https://unknown.example/a/b?c=d")
	redirected("http://example.org/.well-known/acme-challenge/token", "https://example.org/.well-known/acme-challenge/token")
	if _, _, err := pending.present(context.Background(), "example.org", map[string]string{"dns-01": "token.thumbprint"}); err == nil {
		t.Error("A challenge that offers dns-01 alone must fail.")
	}
	presented, remove, err := pending.present(context.Background(), "example.org", map[string]string{"http-01": "token.thumbprint", "dns-01": "other.thumbprint", "tls-alpn-01": "third.thumbprint"})
	if err != nil || presented != "http-01" {
		t.Fatalf("present returned %q and %v.", presented, err)
	}
	if response := responseOf(pending, http.MethodGet, "http://example.org/.well-known/acme-challenge/token", nil); response.StatusCode != http.StatusOK || body(t, response) != "token.thumbprint" {
		t.Errorf("The pending challenge's path responded with %d.", response.StatusCode)
	}
	redirected("http://example.org/.well-known/acme-challenge/other", "https://example.org/.well-known/acme-challenge/other")
	remove()
	redirected("http://example.org/.well-known/acme-challenge/token", "https://example.org/.well-known/acme-challenge/token")
}

func TestAProxiedNameReachesTheUnixSocket(t *testing.T) {
	t.Parallel()

	served := newSites(t)
	socket := filepath.Join(t.TempDir(), "backend")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	backend := &http.Server{Handler: backendHandler}
	go backend.Serve(listener)
	served.proxy = proxyTo(socket)
	response := responseOf(served, http.MethodGet, "https://mta-sts.example.org/.well-known/mta-sts.txt?a=b", nil)
	if got := body(t, response); response.StatusCode != http.StatusOK || got != "GET mta-sts.example.org /.well-known/mta-sts.txt?a=b https" {
		t.Errorf("The proxied name responded with %d and %q.", response.StatusCode, got)
	}

	requireHeaders(t, served.headers, response)
	backend.Close()
	if response := responseOf(served, http.MethodGet, "https://mta-sts.example.org/", nil); response.StatusCode != http.StatusBadGateway {
		t.Errorf("The proxied name responded with %d without its socket's server, and must respond with 502.", response.StatusCode)
	} else {
		requireHeaders(t, served.headers, response)
	}
}

func TestTheServerOffersHTTP11Alone(t *testing.T) {
	t.Parallel()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"example.org"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	server := newServer(newSites(t))
	server.TLSConfig = &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return &tls.Certificate{Certificate: [][]byte{certificate}, PrivateKey: key}, nil
	}}
	go server.ServeTLS(listener, "", "")
	defer server.Close()
	roots := x509.NewCertPool()

	parsed, err := x509.ParseCertificate(certificate)
	if err != nil {
		t.Fatal(err)
	}

	roots.AddCert(parsed)
	connection, err := tls.Dial("tcp", listener.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "example.org", NextProtos: []string{"h2", "http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := connection.ConnectionState().NegotiatedProtocol; got != "http/1.1" {
		t.Errorf("The server chose the protocol %q for a client that offers h2 and http/1.1.", got)
	}
	connection.Close()
	if connection, err := tls.Dial("tcp", listener.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "example.org", NextProtos: []string{"h2"}}); err == nil {
		t.Errorf("The server chose the protocol %q for a client that offers h2 alone, and must refuse the handshake.", connection.ConnectionState().NegotiatedProtocol)
	}
	response, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "example.org"}, ForceAttemptHTTP2: true}}).Get("https://" + listener.Addr().String() + "/plain.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := body(t, response); response.Proto != "HTTP/1.1" || response.Request.Host == "" || got == "" {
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
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	file.Close()
	server := httptest.NewUnstartedServer(nil)
	server.Config = newServer(served)
	server.Config.WriteTimeout = timeout

	server.Start()
	defer server.Close()

	received := func(stall, pause time.Duration) int64 {
		request, err := http.NewRequest(http.MethodGet, server.URL+"/large.bin", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Host = "example.org"
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		time.Sleep(stall)

		var total int64

		for {
			time.Sleep(pause)
			count, err := io.CopyN(io.Discard, response.Body, 1<<20)
			total += count
			if err != nil {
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
