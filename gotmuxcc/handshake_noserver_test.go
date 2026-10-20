package gotmuxcc

import (
	"errors"
	"strings"
	"testing"
)

// exitingTransport models a tmux -C process that has already exited: Lines
// yields the scripted output and closes, Done yields the exit error — which
// carries whatever tmux wrote to stderr — and closes. Send fails, as writing
// to a dead process would.
type exitingTransport struct {
	lines chan string
	done  chan error
}

func newExitingTransport(exitErr error, output ...string) *exitingTransport {
	tr := &exitingTransport{
		lines: make(chan string, len(output)),
		done:  make(chan error, 1),
	}
	for _, line := range output {
		tr.lines <- line
	}
	close(tr.lines)
	if exitErr != nil {
		tr.done <- exitErr
	}
	close(tr.done)
	return tr
}

func (e *exitingTransport) Send(string) error    { return errors.New("transport exited") }
func (e *exitingTransport) Lines() <-chan string { return e.lines }
func (e *exitingTransport) Done() <-chan error   { return e.done }
func (e *exitingTransport) Close() error         { return nil }

// expectDisconnectedClient asserts the client behaves as it does with no
// server: construction succeeds, read-only queries report nothing, and a
// command that needs a server wraps ErrNoServer.
func expectDisconnectedClient(t *testing.T, tmux *Tmux, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("finding no server must not fail construction, got %v", err)
	}
	defer tmux.Close()

	sessions, err := tmux.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions with no server must succeed, got %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("expected no sessions, got %#v", sessions)
	}
	if _, err := tmux.GetServerInformation(); !errors.Is(err, ErrNoServer) {
		t.Fatalf("expected a command needing a server to report ErrNoServer, got %v", err)
	}
}

// TestNewTmuxReportsNoServerWhenConnectIsRefused covers the control client
// started with -N finding no server: tmux prints the reason on stderr and
// exits before writing any guard (client.c: "no server running on" when the
// connect is refused, "error connecting to" otherwise). Either is the
// library's "no server" signal, replacing the exec'd list-sessions probe.
func TestNewTmuxReportsNoServerWhenConnectIsRefused(t *testing.T) {
	for _, stderr := range []string{
		"error connecting to /tmp/sock (No such file or directory)",
		"no server running on /tmp/sock",
	} {
		t.Run(stderr, func(t *testing.T) {
			dialer := &lazyDialer{next: func(int) (controlTransport, error) {
				return newExitingTransport(errors.New(stderr)), nil
			}}
			tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
			expectDisconnectedClient(t, tmux, err)
		})
	}
}

// TestNewTmuxReportsNoServerWhenAttachFindsNoSessions covers a server that is
// running but has nothing to attach to: attach-session fails inside the
// handshake block with "no sessions" (cmd-attach-session.c) and the client
// exits with status 1 and nothing on stderr. Recorded from tmux next-3.9.
func TestNewTmuxReportsNoServerWhenAttachFindsNoSessions(t *testing.T) {
	dialer := &lazyDialer{next: func(int) (controlTransport, error) {
		return newExitingTransport(errors.New("control: tmux exit: exit status 1"),
			"%begin 1792460782 319 0",
			"no sessions",
			"%error 1792460782 319 0",
			"%exit",
		), nil
	}}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	expectDisconnectedClient(t, tmux, err)
}

// TestNewTmuxSurfacesUnexpectedHandshakeFailure guards the boundary of the
// "no server" classification: tmux exiting for any other reason — here a tmux
// too old to know -N — must fail construction with that reason rather than be
// mistaken for an empty socket.
func TestNewTmuxSurfacesUnexpectedHandshakeFailure(t *testing.T) {
	dialer := &lazyDialer{next: func(int) (controlTransport, error) {
		return newExitingTransport(errors.New("tmux: unknown option -- N")), nil
	}}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer))
	if err == nil {
		_ = tmux.Close()
		t.Fatalf("expected construction to fail on an unexpected tmux exit")
	}
	if errors.Is(err, ErrNoServer) {
		t.Fatalf("an unexpected tmux failure must not be reported as ErrNoServer: %v", err)
	}
	if !strings.Contains(err.Error(), "unknown option") {
		t.Fatalf("the error must carry tmux's message, got %v", err)
	}
}
