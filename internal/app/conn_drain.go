package app

import (
	"net"
	"net/http"
	"sync"
)

// unusedConns tracks the connections the HTTP server has accepted but that have
// not yet sent a request. http.Server.Shutdown waits for every connection that
// is not idle, and an accepted connection with no request counts as active
// until the server gives up on it, which can be seconds later. A client that
// connects and stalls would hold shutdown for the whole drain deadline. Shutdown
// closes these connections first. A connection that has a request in progress
// is never closed here.
type unusedConns struct {
	mu sync.Mutex
	m  map[net.Conn]struct{}
}

func newUnusedConns() *unusedConns {
	return &unusedConns{m: map[net.Conn]struct{}{}}
}

// hook is the http.Server ConnState callback. A connection is tracked from
// StateNew until its first request becomes active or it closes.
func (u *unusedConns) hook(conn net.Conn, state http.ConnState) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if state == http.StateNew {
		u.m[conn] = struct{}{}
		return
	}
	delete(u.m, conn)
}

// closeUnused closes every tracked connection that has not sent a request. A
// request that is arriving on one of them is dropped; the client sees a closed
// connection and may retry, and the drain is not held open for it.
func (u *unusedConns) closeUnused() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for conn := range u.m {
		_ = conn.Close()
		delete(u.m, conn)
	}
}
