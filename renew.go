//go:build !renewaltest

package main

import (
	"time"

	dnsertify "varuniyer.net/DNSertify"
)

func renew(certificates *dnsertify.Certificates) {
	for {
		time.Sleep(certificates.RenewDue())
	}
}
