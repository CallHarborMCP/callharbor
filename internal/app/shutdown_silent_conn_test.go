package app

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// A client that connects and sends nothing must not hold shutdown for the whole
// drain deadline. The silent connection is opened before the app's cleanup is
// registered, so it stays open while the app shuts down. The app's cleanup
// asserts run returns within its bound, so a hold fails the test. The drain
// deadline in tests is 5 seconds, and the cleanup waits 10.
func TestShutdownIsNotHeldByConnectionWithoutRequest(t *testing.T) {
	sim, err := chatgptsim.New()
	if err != nil {
		t.Fatal(err)
	}
	simBase := sim.Start()
	t.Cleanup(sim.Close)
	ai := newFakeAI(t, realtime.ProtocolLive)

	// Registered before the app, so it runs after the app's cleanup (LIFO).
	var silent net.Conn
	t.Cleanup(func() {
		if silent != nil {
			_ = silent.Close()
		}
	})
	env := startChatGPTVerifiedApp(t, sim, simBase, ai)
	silent, err = net.Dial("tcp", strings.TrimPrefix(env.base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	// Give the server time to accept the connection before shutdown starts.
	time.Sleep(50 * time.Millisecond)
}
