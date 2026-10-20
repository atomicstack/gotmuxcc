//go:build integration
// +build integration

package gotmuxcc

import (
	"strings"
	"testing"
	"time"
)

// awaitNotificationOf receives from ch until a notification satisfying match
// arrives or the deadline passes; other notifications are skipped.
func awaitNotificationOf(t *testing.T, ch <-chan Notification, timeout time.Duration, desc string, match func(Notification) bool) Notification {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case n, ok := <-ch:
			if !ok {
				t.Fatalf("notification stream closed while waiting for %s", desc)
			}
			if match(n) {
				return n
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

func TestIntegrationNotificationsReportNewWindow(t *testing.T) {
	tmux := newTestTmux(t)
	ch := tmux.Notifications()

	session, err := tmux.GetSessionByName("gotmuxcctest")
	skipIfUnsupported(t, err)
	if err != nil || session == nil {
		t.Fatalf("test session not found: %v", err)
	}
	window, err := session.NewWindow(&NewWindowOptions{DoNotAttach: true})
	if err != nil {
		t.Fatalf("NewWindow returned error: %v", err)
	}

	awaitNotificationOf(t, ch, 5*time.Second, "window-add for "+window.Id, func(n Notification) bool {
		added, ok := n.(*WindowAddNotification)
		return ok && added.WindowID == window.Id
	})
}

// TestIntegrationServerTopologySubscriptionSeesOtherSessions is the point of
// the helper: the control client is attached to the test session, and a
// session created elsewhere still shows up in the subscription's value.
func TestIntegrationServerTopologySubscriptionSeesOtherSessions(t *testing.T) {
	tmux := newTestTmux(t)
	ch := tmux.Notifications()

	if err := tmux.SubscribeServerTopology("topology"); err != nil {
		skipIfUnsupported(t, err)
		t.Fatalf("SubscribeServerTopology returned error: %v", err)
	}
	other, err := tmux.NewSession(&SessionOptions{Name: "topology-other"})
	if err != nil {
		t.Fatalf("NewSession returned error: %v", err)
	}

	changed := awaitNotificationOf(t, ch, 5*time.Second, "subscription-changed covering "+other.Id, func(n Notification) bool {
		changed, ok := n.(*SubscriptionChangedNotification)
		return ok && changed.Name == "topology" && strings.Contains(changed.Value, other.Id+"[")
	}).(*SubscriptionChangedNotification)
	if changed.SessionID == "" || changed.WindowID != "-" || changed.PaneID != "-" {
		t.Fatalf("expected a session-level subscription report, got %#v", changed)
	}
}

// TestIntegrationNoDetachOnDestroyKeepsTheConnection kills the session the
// control client is attached to while another exists: tmux must move the
// client rather than end the connection, and commands must keep working on
// the same connection.
func TestIntegrationNoDetachOnDestroyKeepsTheConnection(t *testing.T) {
	tmux := newTestTmux(t)
	ch := tmux.Notifications()

	if _, err := tmux.NewSession(&SessionOptions{Name: "survivor"}); err != nil {
		t.Fatalf("NewSession returned error: %v", err)
	}
	attached, err := tmux.GetSessionByName("gotmuxcctest")
	if err != nil || attached == nil {
		t.Fatalf("test session not found: %v", err)
	}
	if err := attached.Kill(); err != nil {
		t.Fatalf("Kill returned error: %v", err)
	}

	awaitNotificationOf(t, ch, 5*time.Second, "session-changed to survivor", func(n Notification) bool {
		changed, ok := n.(*SessionChangedNotification)
		return ok && changed.Name == "survivor"
	})
	sessions, err := tmux.ListSessions()
	if err != nil || len(sessions) != 1 || sessions[0].Name != "survivor" {
		t.Fatalf("expected the surviving session over the same connection, got %#v, %v", sessions, err)
	}
	// nothing in the stream may say the connection ended
	settle := time.After(300 * time.Millisecond)
	for {
		select {
		case n := <-ch:
			switch n.(type) {
			case *DisconnectedNotification, *ReconnectedNotification:
				t.Fatalf("the connection should have survived its session's destruction, got %#v", n)
			}
		case <-settle:
			return
		}
	}
}

// TestIntegrationReconnectsAfterServerRestart kills the only session, so the
// server exits, then starts a new one: a subscriber sees the loss and, without
// any command being issued for the purpose, the reconnect.
func TestIntegrationReconnectsAfterServerRestart(t *testing.T) {
	tmux := newTestTmux(t)
	ch := tmux.Notifications()

	only, err := tmux.GetSessionByName("gotmuxcctest")
	if err != nil || only == nil {
		t.Fatalf("test session not found: %v", err)
	}
	// the reply may not make it out before the server exits; either way is fine
	_ = only.Kill()
	awaitNotificationOf(t, ch, 5*time.Second, "disconnected", func(n Notification) bool {
		_, ok := n.(*DisconnectedNotification)
		return ok
	})

	if _, err := tmux.NewSession(&SessionOptions{Name: "restarted"}); err != nil {
		t.Fatalf("NewSession after the server exited returned error: %v", err)
	}
	awaitNotificationOf(t, ch, 5*time.Second, "reconnected", func(n Notification) bool {
		_, ok := n.(*ReconnectedNotification)
		return ok
	})
	sessions, err := tmux.ListSessions()
	if err != nil || len(sessions) != 1 || sessions[0].Name != "restarted" {
		t.Fatalf("expected the restarted server's session, got %#v, %v", sessions, err)
	}
}
