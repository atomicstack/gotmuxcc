package gotmuxcc

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// notifyingTmux returns a client connected through a scripted transport whose
// handshake has completed, plus the transport, so a test can inject
// notification lines exactly as tmux would write them. The transport answers
// a handful of display-message commands so tests can settle the router.
func notifyingTmux(t *testing.T, opts ...ConstructorOption) (*Tmux, *scriptedTransport) {
	t.Helper()
	reply := scriptedResponse{match: "display-message", lines: []string{"%begin 1 1 1", "%end 1 1 1"}}
	tr := connectedTransport(reply, reply, reply, reply)
	dialer := &lazyDialer{next: func(int) (controlTransport, error) { return tr, nil }}
	tmux, err := NewTmuxWithOptions("/tmp/sock", append([]ConstructorOption{WithDialer(dialer)}, opts...)...)
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	t.Cleanup(func() { _ = tmux.Close() })
	return tmux, tr
}

// settle runs a command and waits for its reply. The router handles lines in
// order, so every notification injected before the call has been processed
// when it returns.
func settle(t *testing.T, tmux *Tmux) {
	t.Helper()
	if _, err := tmux.DisplayMessage("", "settle"); err != nil {
		t.Fatalf("settle command failed: %v", err)
	}
}

func awaitNotification(t *testing.T, ch <-chan Notification) Notification {
	t.Helper()
	select {
	case n, ok := <-ch:
		if !ok {
			t.Fatalf("notification channel closed unexpectedly")
		}
		return n
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for a notification")
		return nil
	}
}

func awaitClosed(t *testing.T, ch <-chan Notification) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("notification channel was not closed")
		}
	}
}

func TestNotificationsDeliverTypedAndUnknown(t *testing.T) {
	tmux, tr := notifyingTmux(t)
	ch := tmux.Notifications()

	tr.lines <- "%window-add @1"
	tr.lines <- "%bogus-thing a b"

	added, ok := awaitNotification(t, ch).(*WindowAddNotification)
	if !ok || added.WindowID != "@1" {
		t.Fatalf("expected WindowAddNotification for @1, got %#v", added)
	}
	// tmux adds notifications between releases; an unrecognised one must still
	// reach the consumer rather than vanish.
	unknown, ok := awaitNotification(t, ch).(*UnknownNotification)
	if !ok || unknown.Event.Name != "bogus-thing" || len(unknown.Event.Fields) != 2 || unknown.Event.Raw != "%bogus-thing a b" {
		t.Fatalf("expected UnknownNotification carrying the raw event, got %#v", unknown)
	}
}

// TestNotificationsReportOverflowExactly pins the backpressure contract: a
// subscriber retains exactly its buffer of notifications, drops beyond it are
// counted, and the count is delivered as one OverflowNotification in sequence
// position — after the retained notifications, before anything that arrived
// once there was room again.
func TestNotificationsReportOverflowExactly(t *testing.T) {
	tmux, tr := notifyingTmux(t, WithNotificationBuffer(2))
	ch := tmux.Notifications()

	for i := 1; i <= 4; i++ {
		tr.lines <- fmt.Sprintf("%%window-add @%d", i)
	}
	settle(t, tmux)

	for _, want := range []string{"@1", "@2"} {
		added, ok := awaitNotification(t, ch).(*WindowAddNotification)
		if !ok || added.WindowID != want {
			t.Fatalf("expected %s, got %#v", want, added)
		}
	}
	overflow, ok := awaitNotification(t, ch).(*OverflowNotification)
	if !ok || overflow.Dropped != 2 {
		t.Fatalf("expected OverflowNotification{Dropped: 2}, got %#v", overflow)
	}

	tr.lines <- "%window-add @5"
	added, ok := awaitNotification(t, ch).(*WindowAddNotification)
	if !ok || added.WindowID != "@5" {
		t.Fatalf("expected delivery to resume with @5, got %#v", added)
	}
}

func TestNotificationsChannelClosesOnClose(t *testing.T) {
	tmux, _ := notifyingTmux(t)
	ch := tmux.Notifications()
	if err := tmux.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	awaitClosed(t, ch)
	// a subscription taken after Close is closed as well, never nil
	awaitClosed(t, tmux.Notifications())
}

func TestNotificationsOnNilClientIsClosed(t *testing.T) {
	var tmux *Tmux
	awaitClosed(t, tmux.Notifications())
}

func TestNotificationsContextCancelEndsTheStream(t *testing.T) {
	tmux, tr := notifyingTmux(t)
	ctx, cancel := context.WithCancel(context.Background())
	ch := tmux.NotificationsContext(ctx)
	tr.lines <- "%window-add @1"
	if _, ok := awaitNotification(t, ch).(*WindowAddNotification); !ok {
		t.Fatalf("expected a notification before cancel")
	}
	cancel()
	awaitClosed(t, ch)
	// other subscribers are unaffected
	other := tmux.Notifications()
	tr.lines <- "%window-add @2"
	if added, ok := awaitNotification(t, other).(*WindowAddNotification); !ok || added.WindowID != "@2" {
		t.Fatalf("a cancelled subscription must not affect another, got %#v", added)
	}
}

// TestNotificationsIgnorePercentLinesInsideCommandOutput pins that the router's
// framing rule carries through to the stream: a %-prefixed line inside a
// %begin/%end block is command output, not a notification.
func TestNotificationsIgnorePercentLinesInsideCommandOutput(t *testing.T) {
	tr := connectedTransport(scriptedResponse{match: "display-message", lines: []string{
		"%begin 1 1 1",
		"%window-add @9",
		"%end 1 1 1",
	}})
	dialer := &lazyDialer{next: func(int) (controlTransport, error) { return tr, nil }}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()
	ch := tmux.Notifications()

	out, err := tmux.DisplayMessage("", "capture")
	if err != nil || out != "%window-add @9" {
		t.Fatalf("expected the %%-line as command output, got %q, %v", out, err)
	}
	tr.lines <- "%window-add @1"
	added, ok := awaitNotification(t, ch).(*WindowAddNotification)
	if !ok || added.WindowID != "@1" {
		t.Fatalf("the first notification must be the real one (@1), got %#v", added)
	}
}
