//go:build !renewaltest

package main

import (
	"time"

	dns01certificates "DNS-01-certificates"
)

func renew(certificates *dns01certificates.Certificates) {
	for {
		time.Sleep(certificates.RenewDue())
	}
}
