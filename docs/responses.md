# Responses

httpsd chooses a response by the name of the request's Host header, which it compares in lowercase and without a port. It speaks HTTP/1.1 alone, and a TLS client that offers only HTTP/2 fails its handshake. A client has 10 seconds for a request's header of at most 16 KiB, 30 seconds for the whole request, and two minutes between two requests. A file's response has two minutes for each piece that httpsd writes, so a slow download lasts while its client reads, and it ends for a client that stops reading. Any other response has two minutes.

## Port 443

Every response on port 443 carries the header lines of the configuration's `[headers]` table.

| Name | Response |
| --- | --- |
| The primary name | The response is a file of the site directory (see [The site's files](#the-sites-files)). |
| An alias name | The response is a 301 redirect to the same path and query under `https://` and the primary name. |
| A proxied name | The response is the one that the proxy socket's server gives. |
| Any other name | The response has the status 421. |

The proxy sends each request over HTTP to the Unix socket. The request keeps its Host header, by which the socket's server tells the proxied names apart, and gains the `X-Forwarded-For`, `X-Forwarded-Host`, and `X-Forwarded-Proto` lines. A proxied name responds with 502 while the socket has no server.

## The site's files

The primary name's responses also carry the header lines of `[site_headers]`. The site responds to GET and HEAD, and every other method gets the status 405.

- A path names the file at that place in the site directory. A path that leaves the directory, by `..` or through a symbolic link, gets the page for a missing path.
- A directory's path that ends in a slash names the directory's `index.html`. Without the slash, the response is a 308 redirect to the path with it. The redirect's path has one slash for each run of slashes, and its `.` and `..` elements are resolved.
- A path without a regular file gets the site's `404.html` with the status 404, and a line of text with that status in a site without the page.
- A file may have precompressed copies beside it, `<file>.br` for Brotli and `<file>.gz` for gzip. The response is the copy, among those that exist, whose coding the request's `Accept-Encoding` line gives the most weight, with Brotli first among equal weights. Every other request gets the file itself. The response carries `Vary: Accept-Encoding`.
- The `Content-Type` comes from the file's extension through Go's `mime` package, and it is `application/octet-stream` for an extension that the package lacks.
- A file whose extension is one of `immutable_extensions` carries `Cache-Control: public, max-age=31536000, immutable`.
- Each copy of a file has an `Etag` of its own, from its time and its size, and a `Last-Modified` line. httpsd responds to ranges and conditional requests with the copy that it chose. A file whose time is the Unix epoch or the second after it carries neither line, because an image that gives every file one time would otherwise validate a changed file.

## Port 80

Port 80 responds to the path of a pending `http-01` challenge, under `/.well-known/acme-challenge/`, with the challenge's key authorization. Every other request gets a 308 redirect to its own name, path, and query under `https://`.
