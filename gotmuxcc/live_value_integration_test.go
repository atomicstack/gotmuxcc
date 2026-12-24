//go:build integration
// +build integration

package gotmuxcc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/atomicstack/gotmuxcc/internal/testutil"
)

// TestListPanesWhileForegroundCommandChanges lists panes while a pane's
// foreground process keeps exec'ing programs whose names differ in length.
// tmux looks pane_current_command up from the OS every time the format
// mentions it, so an encoding that expands a variable twice (once for its
// length, once for its value) can see two different values and produce a
// record whose lengths do not match its contents. A shell that is still
// starting does the same thing once; this makes it happen continuously.
func TestListPanesWhileForegroundCommandChanges(t *testing.T) {
	tmux := newTestTmux(t)

	dir := testutil.TempDir(t)
	short := filepath.Join(dir, "aa")
	long := filepath.Join(dir, "bbbbbbbbbbbb")
	for path, next := range map[string]string{short: long, long: short} {
		script := "#!/bin/sh\nexec " + next + "\n"
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatalf("failed to write %s: %v", path, err)
		}
	}

	session, err := tmux.GetSessionByName("gotmuxcctest")
	skipIfUnsupported(t, err)
	if err != nil || session == nil {
		t.Fatalf("test session not found: %v", err)
	}
	if _, err := session.NewWindow(&NewWindowOptions{DoNotAttach: true, ShellCommand: short}); err != nil {
		t.Fatalf("NewWindow: %v", err)
	}

	seen := map[string]bool{}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		panes, err := tmux.ListAllPanes()
		if err != nil {
			t.Fatalf("ListAllPanes while a pane's command was changing: %v", err)
		}
		for _, p := range panes {
			seen[p.CurrentCommand] = true
		}
	}
	if len(seen) < 3 {
		t.Skipf("the pane's command did not visibly change on this platform (saw %v); nothing was exercised", seen)
	}
}

// TestRecordsSurviveSeparatorsInRealValues runs the encoding against a real
// server with values that contain the field terminator, the escape byte and
// other bytes tmux's q: modifier touches.
func TestRecordsSurviveSeparatorsInRealValues(t *testing.T) {
	tmux := newTestTmux(t)

	// No backslash in the name: tmux before bfe215b59 doubles it when
	// sanitising names. The directory below covers the escape byte.
	const windowName = `w|a c;d 'e' "f" {g} $h %i`
	dir := filepath.Join(testutil.TempDir(t), `odd|na\me x#y`)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("failed to create %q: %v", dir, err)
	}

	session, err := tmux.GetSessionByName("gotmuxcctest")
	skipIfUnsupported(t, err)
	if err != nil || session == nil {
		t.Fatalf("test session not found: %v", err)
	}
	window, err := session.NewWindow(&NewWindowOptions{DoNotAttach: true, WindowName: windowName, StartDirectory: dir, ShellCommand: "sleep 300"})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	if window.Name != windowName {
		t.Errorf("window name: got %q, want %q", window.Name, windowName)
	}

	panes, err := window.ListPanes()
	if err != nil || len(panes) != 1 {
		t.Fatalf("ListPanes: %v (%d panes)", err, len(panes))
	}
	pane := panes[0]
	if pane.StartPath != dir {
		t.Errorf("pane start path: got %q, want %q", pane.StartPath, dir)
	}
	// The fields after the odd ones must not have shifted.
	if pane.Id == "" || pane.Id[0] != '%' || pane.Width == 0 || pane.Tty == "" {
		t.Errorf("fields after the odd values shifted: id=%q width=%d tty=%q", pane.Id, pane.Width, pane.Tty)
	}
}
