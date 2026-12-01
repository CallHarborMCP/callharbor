// Command e2eseed fills an existing CallHarbor database with a call history for
// end-to-end tests. It prints a JSON manifest on stdout. The logic lives in
// internal/e2eseed; this file only connects it to the process.
//
// Usage:
//
//	e2eseed --data-dir <dir> --token <token> --owner <username> [--owner <username> ...]
//
// See internal/e2eseed for the environment variables and the manifest format.
package main

import (
	"os"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/e2eseed"
)

func main() {
	os.Exit(e2eseed.Run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, time.Now))
}
