# httpsd

httpsd is an HTTPS server for one static site, written in Go. It serves the site's files under a primary name, redirects alias names to that name, and sends the requests of proxied names to a Unix socket (see [Responses](docs/responses.md)). It obtains a certificate for each name from an ACME server such as Let's Encrypt with the `http-01` challenge, and renews it in the running process. It speaks HTTP/1.1 alone. It binds its two ports itself or takes their listening sockets from its parent process, under which it runs as a user without privileges (see [Running](docs/running.md#the-sockets)). The binary holds httpsd's own code, my DNSertify and TOML-to-JSON packages, and the Go Project's packages (the standard library and the golang.org/x sub-repositories) alone, which one of the checks in [Builds](docs/builds.md) confirms.

## Quickstart

These steps serve a directory under a certificate of Let's Encrypt's staging service. They take a Linux machine whose ports 80 and 443 the internet reaches, a DNS name for that machine, Go, and checkouts of this repository, DNSertify, and TOML-to-JSON in one directory. httpsd is tested on Linux. It builds for macOS and Windows, where it is untested.

1. Build the binary in this repository's checkout:
   ```
   CGO_ENABLED=0 go build -o httpsd .
   ```
2. Make a site directory and a configuration:
   ```
   mkdir -p ~/httpsd-quickstart/site
   echo 'Hello from httpsd.' > ~/httpsd-quickstart/site/index.html
   cat > ~/httpsd-quickstart/httpsd.toml <<EOF
   http_listen = ":80"
   https_listen = ":443"
   site_directory = "$HOME/httpsd-quickstart/site"
   state_file = "$HOME/httpsd-quickstart/certificates.json"
   acme_directory = "https://acme-staging-v02.api.letsencrypt.org/directory"
   EOF
   ```
3. Type the machine's DNS name at the prompt of this command, which stores it for the next steps:
   ```
   read -rp 'DNS name: ' name && echo "$name" > ~/httpsd-quickstart/name
   ```
4. Start httpsd as root, which may bind the two ports. Its log names the new certificate once the ACME server has issued it:
   ```
   sudo ./httpsd -configuration ~/httpsd-quickstart/httpsd.toml -primary-name "$(cat ~/httpsd-quickstart/name)"
   ```
5. In a second terminal, request the site over HTTP. The response redirects to HTTPS:
   ```
   curl -i "http://$(cat ~/httpsd-quickstart/name)/"
   ```
6. Request the site over HTTPS. The staging service's root is outside every client's trusted roots, so `-k` accepts it:
   ```
   curl -k "https://$(cat ~/httpsd-quickstart/name)/"
   ```

[Running](docs/running.md) covers a start as a user without privileges and the directory of Let's Encrypt's production service.

## Documentation

- [Running](docs/running.md) covers the flags, the configuration file, the sockets, the certificates, and what the server reaches.
- [Responses](docs/responses.md) states the response of each name and each port.
- [Builds](docs/builds.md) covers the build and the checks.
- [Tests](docs/tests.md) covers what the Go tests run, the comparison with Caddy, and what only a public machine shows.
