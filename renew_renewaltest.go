//go:build renewaltest

package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	dns01certificates "DNS-01-certificates"
)

// At each SIGUSR1, renew runs one RenewDue under a clock that is past two thirds of a life of 64 to 90 days.
func renew(certificates *dns01certificates.Certificates) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGUSR1)
	for {
		wait := certificates.RenewDue()
		certificates.Now = time.Now
		select {
		case <-time.After(wait):
		case <-signals:
			log.Print("The renewal test sets the clock of the certificates ahead for one RenewDue.")
			certificates.Now = func() time.Time { return time.Now().Add(61 * 24 * time.Hour) }
		}
	}
}
