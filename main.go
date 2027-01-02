// Command httpsd is an HTTPS server for one static site. docs/running.md states its flags and its configuration.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"log"
	"os"
	"strings"

	dnsertify "varuniyer.net/DNSertify"
)

func main() {
	configurationFile := flag.String("configuration", "",
		"This TOML file states the two sockets, the site directory, the headers, the proxy socket, "+
			"the state file of the certificates, and the ACME server.")
	primaryName := flag.String("primary-name", "", "This name serves the site directory.")
	aliasNames := flag.String("alias-names", "",
		"Each of these names, separated by commas, redirects to the primary name.")
	proxiedNames := flag.String("proxied-names", "",
		"The requests of each of these names, separated by commas, go to the proxy socket.")

	flag.Parse()

	if *configurationFile == "" || *primaryName == "" {
		flag.Usage()
		os.Exit(2)
	}

	stated, err := readConfiguration(*configurationFile)
	if err != nil {
		log.Fatal(err)
	}
	// An inherited socket is taken before this program opens a file, whose number could be the socket's.
	httpListener, err := listenOrInherit(context.Background(), stated.HTTPListen)
	if err != nil {
		log.Fatal(err)
	}

	httpsListener, err := listenOrInherit(context.Background(), stated.HTTPSListen)
	if err != nil {
		log.Fatal(err)
	}

	siteDirectory, err := os.OpenRoot(stated.SiteDirectory)
	if err != nil {
		log.Fatal(err)
	}

	served := &sites{
		primaryName:   strings.ToLower(*primaryName),
		aliasNames:    namesOf(*aliasNames),
		proxiedNames:  namesOf(*proxiedNames),
		siteDirectory: siteDirectory,

		headers:             stated.Headers,
		siteHeaders:         stated.SiteHeaders,
		immutableExtensions: stated.ImmutableExtensions,
	}
	if stated.ProxySocket != nil {
		served.proxy = proxyTo(*stated.ProxySocket)
	} else if len(served.proxiedNames) > 0 {
		log.Fatalf("%s must state proxy_socket for the proxied names.", *configurationFile)
	}

	nameSets := make([][]string, 0, 1+len(served.aliasNames)+len(served.proxiedNames))
	nameSets = append(nameSets, []string{served.primaryName})

	for _, name := range append(served.aliasNames, served.proxiedNames...) {
		nameSets = append(nameSets, []string{name})
	}

	pending := new(pendingChallenges)
	pending.keyAuthorizations = map[string]string{}

	certificates, err := dnsertify.Open(
		stated.StateFile, nameSets, stated.ACMEDirectory, dnsertify.HTTPSClient(nil), pending.present)
	if err != nil {
		log.Fatal(err)
	}

	go renew(certificates)
	go func() { log.Fatal(newServer(pending).Serve(httpListener)) }()

	httpsServer := newServer(served)
	httpsServer.TLSConfig = new(tls.Config)
	httpsServer.TLSConfig.GetCertificate = certificates.GetCertificate
	log.Fatal(httpsServer.ServeTLS(httpsListener, "", ""))
}
