# Tests

## The Go tests

`go test` serves a site directory that each test makes, under the headers and the extensions of [`httpsd.toml`](../httpsd.toml), with `example.org` as the primary name.

sites_test.go requires the precompressed copy that each `Accept-Encoding` line selects, with its length and the file's `Content-Type`. It requires the configuration's header lines on the responses of the primary, alias, and proxied names, and the site's own lines on the primary name's responses alone. A range, an `If-None-Match`, and an `If-Modified-Since` must each apply to the chosen copy. A file of the Unix epoch or the second after it must come whole under every validator of a request. A missing path must get the 404 page. So must a directory without an index, and each of six paths that name a file beside the site directory, one of them through a symbolic link. An alias name must redirect with its path and query. An alias name that `-alias-names` states with capital letters must take its requests. An unknown name must get 421. A proxied name must reach a server on a Unix socket and get 502 once that server has closed.

Port 80 must respond to a pending challenge's path until the order ends and redirect every other request. A file of 32 MiB must arrive whole at a client that reads it for three times the server's write timeout, and must stop short for a client that reads nothing for that long. A TLS client that offers HTTP/2 and HTTP/1.1 must get HTTP/1.1, and a client that offers HTTP/2 alone must fail its handshake. A TCP address must give a listener on that address, a name of another form must fail, and the listener of a passed descriptor must have that socket's address.

configuration_test.go requires each key's value from a file, an absent proxy socket where the file states none, and an error for a key outside the configuration's own, a value of another type, a missing or empty required key, and TOML outside the subset.

## The comparison with Caddy

`TestTheSitesRespondAsCaddyDoes` runs where the environment names a Caddy binary:

```
CADDY=/path/to/caddy go test -run TestTheSitesRespondAsCaddyDoes
```

[`testdata/Caddyfile`](../testdata/Caddyfile) states this server's sites as a Caddy configuration. The test starts Caddy with that file's sites over HTTP on loopback and sends 201 requests to both servers. Each pair of responses must share the status, the body, and 16 header lines, apart from the validators and the `Cache-Control` line of a 404 response. The message of the commit that added the test names the requests that stay out of the comparison.

## A public machine

A run on a machine that the internet reaches verifies what loopback leaves out: the first certificates from an ACME server, a restart on the stored certificates, a renewal in the running process, and a name whose challenge fails beside names whose challenges pass.

A certificate comes due after two thirds of its life, so a renewal test has a binary of its own, built with `go build -tags renewaltest`. At each SIGUSR1, that binary sets the clock of its certificates 61 days ahead for one renewal step, which makes a certificate with a life of 90 days due.
