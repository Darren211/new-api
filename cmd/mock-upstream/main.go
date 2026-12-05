// mock-upstream runs a local fault injection endpoint for gateway testing.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/internal/mockupstream"
)

func main() {
	address := flag.String("listen", "127.0.0.1:3200", "HTTP listen address")
	delay := flag.Duration("timeout-delay", 30*time.Second, "delay before responding to a timeout step; set above the gateway timeout")
	flag.Parse()
	server := &http.Server{
		Addr:              *address,
		Handler:           &mockupstream.Server{TimeoutDelay: *delay, Logger: log.Default()},
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("mock upstream listening on %s; user=mock:<unique-request-id>:200 or 429,200 or 429,502 or disconnect or stream-disconnect or timeout", *address)
	log.Fatal(server.ListenAndServe())
}
