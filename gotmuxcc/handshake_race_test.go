package gotmuxcc

import (
	"context"
	"errors"
	"testing"
)

// TestAwaitHandshakeSeesFailureBeforeClosedIsSignalled pins the state a
// router passes through while it fails: its error is recorded and ready is
// released a moment before closed is. A handshake that wakes on ready in that
// window must still report the failure. Reporting success instead handed
// callers a dead connection whose first command failed with tmux's raw
// "no server running on ..." text rather than ErrNoServer, so NewSession did
// not start a server.
func TestAwaitHandshakeSeesFailureBeforeClosedIsSignalled(t *testing.T) {
	dialer := &lazyDialer{next: func(int) (controlTransport, error) { return nil, ErrNoServer }}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	tr := newScriptedTransport(nil)
	r := newRouter(tr, nil)
	// Closing the transport ends the router's read loop. r.close is not used:
	// it waits for a shutdown this half-failed router can no longer perform.
	defer tr.Close()

	// The first half of failAll: the error is set and ready is released, but
	// closed has not been signalled yet.
	r.mu.Lock()
	r.err = errors.New("no server running on /tmp/sock")
	r.mu.Unlock()
	r.readyOnce.Do(func() { close(r.ready) })

	err = tmux.awaitHandshake(context.Background(), r)
	if !errors.Is(err, ErrNoServer) {
		t.Fatalf("expected ErrNoServer from a router that failed before its handshake, got %v", err)
	}
}
