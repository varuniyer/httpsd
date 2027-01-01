# Running

## The command

```
httpsd -configuration /etc/httpsd.toml -primary-name example.org -alias-names www.example.org,example.net -proxied-names mta-sts.example.org
```

`httpsd -h` prints what each flag means. httpsd requires `-configuration` and `-primary-name`. A name may stand in any case, and httpsd holds it in lowercase. httpsd writes its log to standard error and runs until a signal ends it. A start that fails ends with the status 1 and a line that names the cause. A start without one of those two flags prints the flags and ends with the status 2. [Responses](responses.md) states the response of each name.

## The configuration file

The file is TOML in the subset that my TOML-to-JSON package converts, which that repository's docs/language.md states. [`httpsd.toml`](../httpsd.toml) is an example.

| Key | Meaning |
| --- | --- |
| `http_listen` | This key states the listening socket of port 80 (see [The sockets](#the-sockets)). |
| `https_listen` | This key states the listening socket of port 443 (see [The sockets](#the-sockets)). |
| `site_directory` | The primary name serves the files of this directory. |
| `state_file` | This path names the state file of the certificates (see [The certificates](#the-certificates)). |
| `acme_directory` | This is the URL of the ACME server's directory, which begins with `https://`. |
| `proxy_socket` | This path names the Unix socket of the proxied names (see [Port 443](responses.md#port-443)). |
| `immutable_extensions` | This is a list of file extensions in lowercase, each with its period, such as `".css"` (see [The site's files](responses.md#the-sites-files)). |
| `[headers]` | Each key of this table is a header line, and its value is the line's value (see [Port 443](responses.md#port-443)). |
| `[site_headers]` | This table has the form of `[headers]` (see [The site's files](responses.md#the-sites-files)). |

The first five keys are required, and `proxy_socket` is required when `-proxied-names` names a name. The start fails on a key outside this table, on a value of another type, and on a required key that is missing or empty, and the line that it logs names the file.

## The sockets

Each of `http_listen` and `https_listen` is a TCP address, such as `:80` or `192.0.2.1:443`, or a name of the form `fd/N`.

- httpsd binds a TCP address itself. A port below 1024 takes root or `CAP_NET_BIND_SERVICE`, as in the [README's quickstart](../README.md).
- `fd/N` names the listening socket that the process inherits as file descriptor N. A parent process then binds ports 80 and 443, so httpsd runs as an ordinary user with an empty capability set. The init of my [confined](https://github.com/varuniyer/confined) binds the entries of a service's `listen` list and passes them from `fd/3` on, to a service with a user of its own.

## The certificates

httpsd obtains one certificate for each name through my DNS-01-certificates package, so a name whose challenge fails leaves the other names' certificates in place. It responds to the ACME server's `http-01` challenge on port 80. Each name must therefore resolve to the machine, the ACME server must reach port 80, and the name's CAA records, where it has any, must admit the ACME server and `http-01`.

- Let's Encrypt's production directory is `https://acme-v02.api.letsencrypt.org/directory`, and its staging directory is `https://acme-staging-v02.api.letsencrypt.org/directory`.
- The state file holds the account key, the certificate key, and each certificate chain, with the mode 0600. httpsd makes the two keys at its first start. It writes the file through a temporary file in the same directory, so its user must be able to write that directory.
- The first order creates the account and agrees to the ACME server's terms of service. The account's contact list is empty.
- A certificate is renewed when a third of its life or less is left. A failed attempt keeps the certificate in place and comes again after a minute, and then after twice the last wait, up to six hours. The log names each new certificate and each failed attempt.
- A TLS handshake for a name fails while the name lacks a certificate. A client whose server name is outside the flags' names gets the primary name's certificate.
- A renewed certificate serves the next connection of the running process.

## What the server reaches

- It reads the configuration file, the site directory, and the system's resolver configuration and root certificates.
- It writes the directory of the state file.
- It connects to the system's resolvers, to port 443 of the ACME server, and to the proxy socket.
