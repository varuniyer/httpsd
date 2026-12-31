package main

import (
	"crypto/tls"
	"flag"
	"log"
	"os"
	"strings"

	dns01certificates "DNS-01-certificates"
)

func main() {
	configurationFile := flag.String("configuration", "", "This TOML file states the two sockets, the site directory, the headers, the proxy socket, the state file of the certificates, and the ACME server.")
	primaryName := flag.String("primary-name", "", "This name serves the site directory.")
	aliasNames := flag.String("alias-names", "", "Each of these names, separated by commas, redirects to the primary name.")
	proxiedNames := flag.String("proxied-names", "", "The requests of each of these names, separated by commas, go to the proxy socket.")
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
	httpListener, err := listenOrInherit(stated.HTTPListen)
	if err != nil {
		log.Fatal(err)
	}
	httpsListener, err := listenOrInherit(stated.HTTPSListen)
	if err != nil {
		log.Fatal(err)
	}
	siteDirectory, err := os.OpenRoot(stated.SiteDirectory)
	if err != nil {
		log.Fatal(err)
	}
	served := &sites{
		primaryName:   *primaryName,
		aliasNames:    strings.FieldsFunc(*aliasNames, isComma),
		proxiedNames:  strings.FieldsFunc(*proxiedNames, isComma),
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
	nameSets := [][]string{{served.primaryName}}
	for _, name := range append(served.aliasNames, served.proxiedNames...) {
		nameSets = append(nameSets, []string{name})
	}
	pending := &pendingChallenges{keyAuthorizations: map[string]string{}}
	certificates, err := dns01certificates.Open(stated.StateFile, nameSets, stated.ACMEDirectory, dns01certificates.HTTPSClient(nil), pending.present)
	if err != nil {
		log.Fatal(err)
	}
	go renew(certificates)
	go func() { log.Fatal(newServer(pending).Serve(httpListener)) }()
	httpsServer := newServer(served)
	httpsServer.TLSConfig = &tls.Config{GetCertificate: certificates.GetCertificate}
	log.Fatal(httpsServer.ServeTLS(httpsListener, "", ""))
}

func isComma(character rune) bool {
	return character == ','
}
