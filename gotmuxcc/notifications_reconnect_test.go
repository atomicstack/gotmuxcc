package gotmuxcc

import (
	"errors"
	"testing"
	"time"
)

// scriptedDialer hands out the given transports in order and fails any dial
// beyond them, so a test can see exactly how many connections were opened.
func scriptedDialer(transports ...*scriptedTransport) *lazyDialer {
	return &lazyDialer{next: func(call int) (controlTransport, error) {
		if call > len(transports) {
			return nil, errors.New("unexpected extra dial")
		}
		return transports[call-1], nil
	}}
}

// TestNotificationsSurviveReconnectWithoutCommands pins the stream's lifetime:
// it belongs to the client, not to a connection. When tmux exits the subscriber
// learns of it, the client redials on its own — no command is needed to bring
// the connection back — announces the new connection, and notifications from
// it continue on the same channel.
func TestNotificationsSurviveReconnectWithoutCommands(t *testing.T) {
	first, second := connectedTransport(), connectedTransport()
	dialer := scriptedDialer(first, second)
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()
	ch := tmux.Notifications()

	_ = first.Close() // tmux exited, e.g. its last session was killed

	if _, ok := awaitNotification(t, ch).(*DisconnectedNotification); !ok {
		t.Fatalf("expected DisconnectedNotification when the connection ended")
	}
	if _, ok := awaitNotification(t, ch).(*ReconnectedNotification); !ok {
		t.Fatalf("expected ReconnectedNotification once the client redialed")
	}
	if dialer.count() != 2 {
		t.Fatalf("expected exactly one redial, got %d dials", dialer.count())
	}

	second.lines <- "%window-add @2"
	added, ok := awaitNotification(t, ch).(*WindowAddNotification)
	if !ok || added.WindowID != "@2" {
		t.Fatalf("expected the new connection's notifications on the same channel, got %#v", added)
	}
}

// TestNoRedialWithoutSubscribers pins that a client nobody is listening to keeps
// the lazy behaviour: tmux exiting does not make it dial again until a command
// needs a connection.
func TestNoRedialWithoutSubscribers(t *testing.T) {
	first := connectedTransport()
	dialer := scriptedDialer(first, connectedTransport())
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	_ = first.Close()
	time.Sleep(300 * time.Millisecond)
	if dialer.count() != 1 {
		t.Fatalf("a client with no subscribers must not redial on its own, got %d dials", dialer.count())
	}
}

// TestSubscribingWhileDisconnectedStartsRedialing covers a client constructed
// with no server: a subscriber must not sit on a silent stream forever, so
// subscribing starts the redial loop, which keeps trying with backoff until a
// server appears.
func TestSubscribingWhileDisconnectedStartsRedialing(t *testing.T) {
	dialer := &lazyDialer{next: func(call int) (controlTransport, error) {
		if call <= 2 {
			return nil, ErrNoServer
		}
		return connectedTransport(), nil
	}}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	ch := tmux.Notifications()
	if _, ok := awaitNotification(t, ch).(*ReconnectedNotification); !ok {
		t.Fatalf("expected ReconnectedNotification once a server appeared")
	}
	if dialer.count() != 3 {
		t.Fatalf("expected the constructor's probe plus two redial attempts, got %d dials", dialer.count())
	}
}

// TestCloseStopsRedialing pins that Close ends the redial loop along with the
// stream, so a closed client never spawns another tmux.
func TestCloseStopsRedialing(t *testing.T) {
	dialer := &lazyDialer{next: func(int) (controlTransport, error) { return nil, ErrNoServer }}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	ch := tmux.Notifications()
	deadline := time.Now().Add(2 * time.Second)
	for dialer.count() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("redial loop never started; dials=%d", dialer.count())
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := tmux.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	awaitClosed(t, ch)
	settled := dialer.count()
	time.Sleep(300 * time.Millisecond)
	if dialer.count() != settled {
		t.Fatalf("a closed client kept redialing: %d -> %d dials", settled, dialer.count())
	}
}
