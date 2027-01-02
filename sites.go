package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A precompressedCopy is a content coding under which the site's build writes a copy of a file
// beside the file, with the extension that the copy's name adds to the file's.
type precompressedCopy struct{ coding, extension string }

func newServer(handler http.Handler) *http.Server {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)

	server := new(http.Server)
	server.Handler, server.Protocols, server.MaxHeaderBytes = handler, protocols, 16<<10
	server.ReadHeaderTimeout, server.ReadTimeout = 10*time.Second, 30*time.Second
	server.WriteTimeout, server.IdleTimeout = 2*time.Minute, 2*time.Minute

	return server
}

// A deadlineMovingWriter gives each write of a response the server's WriteTimeout anew, so the timeout ends
// the response of a client that stops reading and leaves the length of a download open.
type deadlineMovingWriter struct {
	http.ResponseWriter

	connection *http.ResponseController
	timeout    time.Duration
}

func (moving deadlineMovingWriter) Write(content []byte) (int, error) {
	// A failed call leaves the connection's deadline as it was.
	_ = moving.connection.SetWriteDeadline(time.Now().Add(moving.timeout))

	written, err := moving.ResponseWriter.Write(content)
	if err != nil {
		return written, fmt.Errorf("write the response: %w", err)
	}

	return written, nil
}

// namesOf returns the names of a flag's list in lowercase, as hostname states the name of a request.
func namesOf(list string) []string {
	return strings.FieldsFunc(strings.ToLower(list), func(character rune) bool { return character == ',' })
}

func hostname(request *http.Request) string {
	host := request.Host

	name, _, err := net.SplitHostPort(host)
	if err == nil {
		host = name
	}

	return strings.ToLower(host)
}

type sites struct {
	primaryName   string
	aliasNames    []string
	proxiedNames  []string
	siteDirectory *os.Root
	proxy         http.Handler

	headers             map[string]string
	siteHeaders         map[string]string
	immutableExtensions []string
}

func (served *sites) ServeHTTP(responseWriter http.ResponseWriter, request *http.Request) {
	for headerName, value := range served.headers {
		responseWriter.Header().Set(headerName, value)
	}

	switch host := hostname(request); {
	case host == served.primaryName:
		served.serveFile(responseWriter, request)
	case slices.Contains(served.aliasNames, host):
		responseWriter.Header().Set("Location", "https://"+served.primaryName+request.URL.RequestURI())
		responseWriter.WriteHeader(http.StatusMovedPermanently)
	case slices.Contains(served.proxiedNames, host):
		served.proxy.ServeHTTP(responseWriter, request)
	default:
		http.Error(responseWriter, "The server responds to the names of its sites alone.", http.StatusMisdirectedRequest)
	}
}

// openFile opens the regular file at the path in the site directory, which os.Root keeps every path inside.
func (served *sites) openFile(filePath string) (*os.File, os.FileInfo, error) {
	opened, err := served.siteDirectory.Open(filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", filePath, err)
	}

	info, err := opened.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s must be a regular file", filePath)
	}

	if err != nil {
		_ = opened.Close()

		return nil, nil, err
	}

	return opened, info, nil
}

func (served *sites) serveFile(responseWriter http.ResponseWriter, request *http.Request) {
	header := responseWriter.Header()
	for headerName, value := range served.siteHeaders {
		header.Set(headerName, value)
	}

	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		header.Set("Allow", "GET, HEAD")
		http.Error(responseWriter, "The site responds to GET and HEAD alone.", http.StatusMethodNotAllowed)

		return
	}

	filePath := strings.TrimPrefix(request.URL.Path, "/")
	if filePath == "" {
		filePath = "."
	}

	info, err := served.siteDirectory.Stat(filePath)
	if err == nil && info.IsDir() {
		// A page's relative links resolve against its directory only under a path that ends in a slash.
		if !strings.HasSuffix(request.URL.Path, "/") {
			// path.Clean leaves one slash at the start of a rooted path, so the Location names a path of this
			// site, whatever the request's path begins with.
			request.URL.Path = strings.TrimSuffix(path.Clean(request.URL.Path), "/") + "/"
			http.Redirect(responseWriter, request, request.URL.RequestURI(), http.StatusPermanentRedirect)

			return
		}

		filePath = path.Join(filePath, "index.html")
		info, err = served.siteDirectory.Stat(filePath)
	}

	header.Set("Vary", "Accept-Encoding")

	status := http.StatusOK
	if err != nil || !info.Mode().IsRegular() {
		filePath, status = "404.html", http.StatusNotFound
	}
	// The Accept-Encoding lines give each coding a weight (RFC 9110 section 12.5.3).
	weights := map[string]float64{}

	for _, line := range request.Header.Values("Accept-Encoding") {
		for item := range strings.SplitSeq(strings.ToLower(line), ",") {
			coding, parameter, weighted := strings.Cut(item, ";")
			weight := 1.0

			if weighted {
				parsed, malformed := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(parameter), "q="), 64)
				if malformed != nil {
					continue
				}

				weight = parsed
			}

			weights[strings.TrimSpace(coding)] = weight
		}
	}
	// The copies stand in the order in which the server prefers them among equal weights.
	accepted := slices.DeleteFunc(
		[]precompressedCopy{{"br", ".br"}, {"gzip", ".gz"}},
		func(precompressed precompressedCopy) bool {
			weight, stated := weights[precompressed.coding]

			return !stated || weight <= 0
		})
	slices.SortStableFunc(accepted, func(first, second precompressedCopy) int {
		return cmp.Compare(weights[second.coding], weights[first.coding])
	})

	var content *os.File
	for _, precompressed := range accepted {
		content, info, err = served.openFile(filePath + precompressed.extension)
		if err == nil {
			header.Set("Content-Encoding", precompressed.coding)

			break
		}
	}

	if content == nil {
		content, info, err = served.openFile(filePath)
		if err != nil {
			http.Error(responseWriter, "The site's files are at other paths.", http.StatusNotFound)

			return
		}
	}

	defer func() { _ = content.Close() }()

	extension := path.Ext(filePath)

	contentType := mime.TypeByExtension(extension)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	header.Set("Content-Type", contentType)
	// A request has a write deadline to move only where an http.Server with a WriteTimeout serves it.
	server, isServed := request.Context().Value(http.ServerContextKey).(*http.Server)
	if isServed && server.WriteTimeout > 0 {
		responseWriter = deadlineMovingWriter{responseWriter, http.NewResponseController(responseWriter), server.WriteTimeout}
	}

	size := info.Size()

	contentLength := strconv.FormatInt(size, 10)
	if status == http.StatusNotFound {
		header.Set("Content-Length", contentLength)
		responseWriter.WriteHeader(status)
		// A client that left ends the copy.
		_, _ = io.Copy(responseWriter, content)

		return
	}

	if slices.Contains(served.immutableExtensions, strings.ToLower(extension)) {
		header.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	// mkfs.erofs -T0 gives every file one of these two times.
	modified := info.ModTime()
	if seconds := modified.Unix(); seconds == 0 || seconds == 1 {
		// ServeContent sends Last-Modified for every time but the zero time, which is its interface for that choice.
		modified = time.Time{}
	} else {
		header.Set("ETag", `"`+strconv.FormatInt(modified.UnixNano(), 36)+"-"+strconv.FormatInt(size, 36)+`"`)
	}
	// ServeContent leaves the length of a whole response with a Content-Encoding unstated.
	if header.Get("Content-Encoding") != "" && request.Header.Get("Range") == "" {
		header.Set("Content-Length", contentLength)
	}

	http.ServeContent(responseWriter, request, "", modified, content)
}

// The pendingChallenges serve port 80. keyAuthorizations holds the key authorization of each pending
// http-01 challenge under the challenge's token (RFC 8555 section 8.3).
type pendingChallenges struct {
	keyAuthorizations map[string]string
	mutex             sync.Mutex
}

func (pending *pendingChallenges) ServeHTTP(responseWriter http.ResponseWriter, request *http.Request) {
	if token, isChallenge := strings.CutPrefix(request.URL.Path, "/.well-known/acme-challenge/"); isChallenge {
		pending.mutex.Lock()
		keyAuthorization, found := pending.keyAuthorizations[token]
		pending.mutex.Unlock()

		if found {
			responseWriter.Header().Set("Content-Type", "application/octet-stream")
			// A client that left gets no key authorization.
			_, _ = io.WriteString(responseWriter, keyAuthorization)

			return
		}
	}

	responseWriter.Header().Set("Location", "https://"+hostname(request)+request.URL.RequestURI())
	responseWriter.WriteHeader(http.StatusPermanentRedirect)
}

// present is a Present of DNSertify, which serves a name's http-01 key authorization until the order ends.
func (pending *pendingChallenges) present(
	_ context.Context, name string, challenges map[string]string,
) (string, func(), error) {
	keyAuthorization, offered := challenges["http-01"]
	if !offered {
		return "", nil, fmt.Errorf("the ACME server must offer the http-01 challenge for %s", name)
	}
	// A key authorization is the token, a period, and the account key's thumbprint (RFC 8555 section 8.1).
	token, _, _ := strings.Cut(keyAuthorization, ".")

	pending.mutex.Lock()
	pending.keyAuthorizations[token] = keyAuthorization
	pending.mutex.Unlock()

	return "http-01", func() {
		pending.mutex.Lock()
		delete(pending.keyAuthorizations, token)
		pending.mutex.Unlock()
	}, nil
}

func proxyTo(socket string) *httputil.ReverseProxy {
	transport := new(http.Transport)
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		connection, err := new(net.Dialer).DialContext(ctx, "unix", socket)
		if err != nil {
			return nil, fmt.Errorf("dial %s: %w", socket, err)
		}

		return connection, nil
	}

	proxy := new(httputil.ReverseProxy)
	proxy.Transport = transport
	proxy.Rewrite = func(proxied *httputil.ProxyRequest) {
		proxied.Out.URL.Scheme, proxied.Out.URL.Host = "http", proxied.In.Host
		proxied.SetXForwarded()
	}

	return proxy
}

// listenOrInherit returns a listening socket on the TCP address, or, for fd/N in the address's place,
// the listening socket that the process holds as descriptor N.
func listenOrInherit(ctx context.Context, address string) (net.Listener, error) {
	number, isDescriptor := strings.CutPrefix(address, "fd/")
	if !isDescriptor {
		listener, err := new(net.ListenConfig).Listen(ctx, "tcp", address)
		if err != nil {
			return nil, fmt.Errorf("listen on %s: %w", address, err)
		}

		return listener, nil
	}

	parsed, err := strconv.ParseUint(number, 10, 31)
	if err != nil {
		return nil, fmt.Errorf("%s must name a descriptor by its number: %w", address, err)
	}

	socket := os.NewFile(uintptr(parsed), address)

	defer func() { _ = socket.Close() }()

	listener, err := net.FileListener(socket)
	if err != nil {
		return nil, fmt.Errorf("take the socket %s: %w", address, err)
	}

	return listener, nil
}
