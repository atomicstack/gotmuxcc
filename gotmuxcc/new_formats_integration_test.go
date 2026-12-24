//go:build integration
// +build integration

package gotmuxcc

import (
	"testing"
	"time"
)

// TestPaneReportsProgramStatus has a pane report its status with OSC 7501 and
// checks the Pane fields against what tmux itself says. The test is skipped
// on a tmux that does not know the formats.
func TestPaneReportsProgramStatus(t *testing.T) {
	tmux := newTestTmux(t)

	session, err := tmux.GetSessionByName("gotmuxcctest")
	skipIfUnsupported(t, err)
	if err != nil || session == nil {
		t.Fatalf("test session not found: %v", err)
	}
	// tmux wants msg base64-encoded and drops the whole report otherwise;
	// aGVsbG8 is "hello".
	const report = `printf '\033]7501;state=blocked:kind=permission:app=demo:msg=aGVsbG8\033\\'; sleep 300`
	window, err := session.NewWindow(&NewWindowOptions{DoNotAttach: true, ShellCommand: report})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	panes, err := window.ListPanes()
	if err != nil || len(panes) != 1 {
		t.Fatalf("ListPanes: %v (%d panes)", err, len(panes))
	}
	id := panes[0].Id

	raw := func(format string) string {
		out, err := tmux.Command("display-message", "-p", "-t", id, format)
		if err != nil {
			t.Fatalf("display-message %s: %v", format, err)
		}
		return out
	}

	supported := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw("#{pane_program_state}") != "" {
			supported = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !supported {
		t.Skip("this tmux did not record an OSC 7501 program status")
	}

	panes, err = window.ListPanes()
	if err != nil || len(panes) != 1 {
		t.Fatalf("ListPanes: %v (%d panes)", err, len(panes))
	}
	pane := panes[0]
	if pane.ProgramState != "blocked" {
		t.Errorf("ProgramState: got %q, want %q", pane.ProgramState, "blocked")
	}
	if pane.ProgramKind != "permission" || pane.ProgramName != "demo" || pane.ProgramMessage != "hello" {
		t.Errorf("program status: got kind=%q name=%q message=%q, want permission, demo, hello",
			pane.ProgramKind, pane.ProgramName, pane.ProgramMessage)
	}
}
