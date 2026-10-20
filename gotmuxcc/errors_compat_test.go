package gotmuxcc

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atomicstack/gotmuxcc/internal/testutil"
)

// TestCommandErrorCarriesTmuxMessage pins that a command tmux rejects surfaces
// as a *CommandError a caller can test for with errors.As, carrying the text
// tmux printed and the command that was sent. Transport failures are not
// CommandErrors, so the two are distinguishable without string matching.
func TestCommandErrorCarriesTmuxMessage(t *testing.T) {
	ft := newFakeTransport()
	r := newRouterWithInit(ft, false)
	defer r.close()
	tmux := &Tmux{transport: ft, router: r}

	go func() {
		<-ft.sendC
		ft.lines <- "%begin 1 1 1"
		ft.lines <- "can't find session: nope"
		ft.lines <- "%error 1 1 1"
	}()

	_, err := tmux.Command("has-session", "-t", "nope")
	var cmdErr *CommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("expected a *CommandError, got %T: %v", err, err)
	}
	if cmdErr.Message != "can't find session: nope" || !strings.HasPrefix(cmdErr.Command, "has-session") {
		t.Fatalf("unexpected CommandError: %#v", cmdErr)
	}
}

// TestClosedClientReportsErrClosed pins that commands on a closed client fail
// with an error the caller can identify as "I closed it".
func TestClosedClientReportsErrClosed(t *testing.T) {
	tmux, _ := notifyingTmux(t)
	if err := tmux.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}
	if _, err := tmux.ListSessions(); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close, got %v", err)
	}
}

// TestListWindowsReportsMissingSession pins that tmux rejecting list-windows
// is reported, not turned into an empty list: a session that has gone away is
// an error the caller must see, not a session with no windows.
func TestListWindowsReportsMissingSession(t *testing.T) {
	rejected := []string{"%begin 1 1 1", "can't find session", "%error 1 1 1"}
	tmux := scriptedTmux(t, []scriptedResponse{
		{match: "list-windows -t $9", lines: rejected},
		{match: "list-windows -t gone", lines: rejected},
	})
	session := &Session{Id: "$9", Name: "gone", tmux: tmux}

	windows, err := session.ListWindows()
	var cmdErr *CommandError
	if err == nil || !errors.As(err, &cmdErr) {
		t.Fatalf("expected tmux's rejection to be reported, got windows=%#v err=%v", windows, err)
	}
}

// TestListAllWindowsReportsAggregateError pins that a failing list-windows -a
// is reported as such, with no per-session scan behind it that could hand back
// partial data with a nil error.
func TestListAllWindowsReportsAggregateError(t *testing.T) {
	tr := newScriptedTransport([]scriptedResponse{
		{match: "list-windows -a", lines: []string{"%begin 1 1 1", "aggregate unavailable", "%error 1 1 1"}},
	})
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	windows, err := tmux.ListAllWindows()
	var cmdErr *CommandError
	if err == nil || !errors.As(err, &cmdErr) || windows != nil {
		t.Fatalf("expected the aggregate error and no windows, got windows=%#v err=%v", windows, err)
	}
	tr.mu.Lock()
	sent := append([]string(nil), tr.sent...)
	tr.mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("expected exactly one command and no fallback scan, got %q", sent)
	}
}

func TestListAllPanesReportsAggregateError(t *testing.T) {
	tr := newScriptedTransport([]scriptedResponse{
		{match: "list-panes -a", lines: []string{"%begin 1 1 1", "aggregate unavailable", "%error 1 1 1"}},
	})
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	panes, err := tmux.ListAllPanes()
	var cmdErr *CommandError
	if err == nil || !errors.As(err, &cmdErr) || panes != nil {
		t.Fatalf("expected the aggregate error and no panes, got panes=%#v err=%v", panes, err)
	}
	tr.mu.Lock()
	sent := append([]string(nil), tr.sent...)
	tr.mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("expected exactly one command and no fallback scan, got %q", sent)
	}
}

// TestAttachSessionRunsOnTheTerminal pins gotmux's semantics for
// Session.AttachSession: it runs `tmux attach-session` with this process's
// terminal, honouring the Output and Error writers, and blocks until the
// client detaches. Nothing goes over the control connection, whose own session
// is not what the caller asked to attach.
func TestAttachSessionRunsOnTheTerminal(t *testing.T) {
	var got struct {
		binary, socket string
		args           []string
		stdout, stderr io.Writer
	}
	stubTmuxInteractive(t, func(binary string, _ []string, socketPath string, args []string, _ io.Reader, stdout, stderr io.Writer) error {
		got.binary, got.socket, got.args, got.stdout, got.stderr = binary, socketPath, args, stdout, stderr
		return nil
	})
	tmux, tr := notifyingTmux(t, WithTmuxBinary("/opt/tmux/bin/tmux"))
	session := &Session{Id: "$3", Name: "work", tmux: tmux}

	var out, errw bytes.Buffer
	err := session.AttachSession(&AttachSessionOptions{DetachClients: true, WorkingDir: "/srv", Output: &out, Error: &errw})
	if err != nil {
		t.Fatalf("AttachSession returned error: %v", err)
	}
	want := []string{"attach-session", "-t", "$3", "-d", "-c", "/srv"}
	if got.binary != "/opt/tmux/bin/tmux" || got.socket != "/tmp/sock" || strings.Join(got.args, " ") != strings.Join(want, " ") {
		t.Fatalf("unexpected attach invocation: binary=%q socket=%q args=%q", got.binary, got.socket, got.args)
	}
	if got.stdout != &out || got.stderr != &errw {
		t.Fatalf("AttachSession must honour the Output and Error writers")
	}
	tr.mu.Lock()
	sent := append([]string(nil), tr.sent...)
	tr.mu.Unlock()
	for _, cmd := range sent {
		if strings.HasPrefix(cmd, "attach-session") {
			t.Fatalf("attach-session must not be sent over the control connection, got %q", sent)
		}
	}
}

// TestIsInstalledLooksUpTmuxOnPath restores gotmux's IsInstalled.
func TestIsInstalledLooksUpTmuxOnPath(t *testing.T) {
	dir := testutil.TempDir(t)
	t.Setenv("PATH", dir)
	if IsInstalled() {
		t.Fatalf("expected IsInstalled to be false with no tmux on PATH")
	}
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("failed to write fake tmux: %v", err)
	}
	if !IsInstalled() {
		t.Fatalf("expected IsInstalled to find the tmux on PATH")
	}
}
