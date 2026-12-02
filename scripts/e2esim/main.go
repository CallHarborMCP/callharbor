// Command e2esim is the test-only environment helper for the Compose end-to-end
// suite. It is not part of the production binary.
//
// Roles:
//
//	e2esim init <output-dir>   write a fresh per-run bundle: CA and leaf
//	                           certificates, master key, simulator keys and the
//	                           Telnyx webhook Ed25519 keypair
//	e2esim telnyx              serve the Telnyx Call Control simulator
//	e2esim voice               serve the voice provider simulator (scripted)
//
// Configuration for telnyx and voice comes only from the environment and from
// files it names. See internal/e2esim for the variable names.
package main

import (
	"crypto/rand"
	"os"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/e2esim"
)

func main() {
	os.Exit(e2esim.Main(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, time.Now(), rand.Reader))
}
