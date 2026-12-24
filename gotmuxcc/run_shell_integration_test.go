//go:build integration
// +build integration

package gotmuxcc

import (
	"sync"
	"testing"
	"time"
)

// TestRunShellWaitKeepsRepliesPaired issues commands while a run-shell is
// still waiting on its child. Since tmux e2d9d94dc (2026-11-27) a control
// client's run-shell defers its %begin until the command completes, so
// notifications raised during the wait reach the client outside any block.
// Every request must get its own reply, including when a hook fires during
// the wait and contributes an unrequested block of its own.
func TestRunShellWaitKeepsRepliesPaired(t *testing.T) {
	tmux := newTestTmux(t)
	ch := tmux.Notifications()

	session, err := tmux.GetSessionByName("gotmuxcctest")
	skipIfUnsupported(t, err)
	if err != nil || session == nil {
		t.Fatalf("test session not found: %v", err)
	}
	windows, err := session.ListWindows()
	if err != nil || len(windows) == 0 {
		t.Fatalf("ListWindows: %v (%d windows)", err, len(windows))
	}
	window := windows[0]

	if _, err := tmux.Command("set-hook", "-g", "after-rename-window", "display-message -p hook-output"); err != nil {
		t.Fatalf("set-hook: %v", err)
	}

	// Before e2d9d94dc run-shell's block closes at once, empty, and the output
	// arrives later outside any block, so it cannot be returned to the caller.
	// Reply pairing is still checked on such a server; the output is not.
	probe, err := tmux.Command("run-shell", "echo probe")
	if err != nil {
		t.Fatalf("run-shell probe: %v", err)
	}
	deferred := probe == "probe"
	if !deferred {
		t.Log("this tmux predates deferred run-shell guards (e2d9d94dc); run-shell output is not checked")
	}

	var (
		wg        sync.WaitGroup
		shellOut  string
		shellErr  error
		renameErr error
		markerOut string
		markerErr error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		shellOut, shellErr = tmux.Command("run-shell", "sleep 1; echo from-run-shell")
	}()

	// Let run-shell reach the server and start waiting before the rest is
	// written, so these are queued behind a blocked command.
	time.Sleep(300 * time.Millisecond)
	wg.Add(1)
	go func() {
		defer wg.Done()
		renameErr = window.Rename("during")
		markerOut, markerErr = tmux.Command("display-message", "-p", "marker")
	}()
	wg.Wait()

	if shellErr != nil || (deferred && shellOut != "from-run-shell") {
		t.Errorf("run-shell: got %q, %v; want %q", shellOut, shellErr, "from-run-shell")
	}
	if renameErr != nil {
		t.Errorf("rename-window during the wait: %v", renameErr)
	}
	if markerErr != nil || markerOut != "marker" {
		t.Errorf("display-message after the wait: got %q, %v; want %q", markerOut, markerErr, "marker")
	}

	awaitNotificationOf(t, ch, 5*time.Second, "window-renamed for "+window.Id, func(n Notification) bool {
		renamed, ok := n.(*WindowRenamedNotification)
		return ok && renamed.WindowID == window.Id && renamed.Name == "during"
	})

	// The connection must still pair replies correctly afterwards.
	for i := 0; i < 3; i++ {
		out, err := tmux.Command("display-message", "-p", "after")
		if err != nil || out != "after" {
			t.Fatalf("reply %d after the sequence: got %q, %v; want %q", i, out, err, "after")
		}
	}

	// A failing shell command is not a tmux error: it replies through %end
	// with tmux's own message as the body.
	out, err := tmux.Command("run-shell", "exit 3")
	if err != nil || (deferred && out != "'exit 3' returned 3") {
		t.Errorf("run-shell 'exit 3': got %q, %v", out, err)
	}
}
