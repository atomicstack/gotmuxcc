package gotmuxcc

import (
	"strings"
	"testing"
	"time"
)

// TestConnectSetsNoDetachOnDestroy pins that every connection asks tmux to keep
// this control client alive when its session is destroyed while other sessions
// exist (server-fn.c, CLIENT_NO_DETACH_ON_DESTROY): tmux then moves the client
// to another session instead of exiting it, so the connection and its
// subscriptions survive. The flag goes out right after the handshake, before
// any user command.
func TestConnectSetsNoDetachOnDestroy(t *testing.T) {
	rt := newRecordTransport()
	seedInitialHandshake(rt)
	tmux, err := NewTmuxWithOptions("", wedgedDialer(rt))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	select {
	case cmd := <-rt.sendC:
		if cmd != "refresh-client -f no-detach-on-destroy" {
			t.Fatalf("expected the no-detach-on-destroy flag as the first command, got %q", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the no-detach-on-destroy flag was never sent")
	}
}

// TestWithNoDetachOnDestroyFalseSkipsTheFlag covers the opt-out: nothing is
// sent on connect, and the first command on the wire is the caller's.
func TestWithNoDetachOnDestroyFalseSkipsTheFlag(t *testing.T) {
	rt := newRecordTransport()
	seedInitialHandshake(rt)
	tmux, err := NewTmuxWithOptions("", wedgedDialer(rt), WithNoDetachOnDestroy(false))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	result := make(chan bool, 1)
	go func() { result <- tmux.HasSession("main") }()
	select {
	case cmd := <-rt.sendC:
		if !strings.HasPrefix(cmd, "has-session") {
			t.Fatalf("expected the caller's command first, got %q", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("has-session was never sent")
	}
	rt.respond("%begin 1 1 1", "%end 1 1 1")
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("has-session must succeed when its reply pairs with it")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("has-session never returned")
	}
}
