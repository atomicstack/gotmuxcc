package gotmuxcc

import (
	"io"
	"strings"
	"sync"
	"testing"
)

type simpleTransport struct {
	sendMu sync.Mutex
	sent   []string

	lines chan string
	done  chan error
	sendC chan string
}

func newSimpleTransport() *simpleTransport {
	return &simpleTransport{
		lines: make(chan string, 32),
		done:  make(chan error, 1),
		sendC: make(chan string, 1),
	}
}

func (s *simpleTransport) Send(cmd string) error {
	s.sendMu.Lock()
	s.sent = append(s.sent, cmd)
	s.sendMu.Unlock()
	select {
	case s.sendC <- cmd:
	default:
	}
	return nil
}

func (s *simpleTransport) Lines() <-chan string { return s.lines }
func (s *simpleTransport) Done() <-chan error   { return s.done }
func (s *simpleTransport) Close() error {
	close(s.lines)
	close(s.done)
	return nil
}

func TestSessionListAndGet(t *testing.T) {
	tr := newSimpleTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	go func() {
		for range tr.sendC {
			tr.lines <- "%begin 1 1 1"
			tr.lines <- formatRecord(variablesOf((*query).sessionVars), map[string]string{varSessionName: "sess-1", varSessionId: "$1", varSessionPath: "/tmp", varSessionWindows: "3"})
			tr.lines <- "%end 1 1 1"
		}
	}()

	sessions, err := tmux.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions returned error: %v", err)
	}
	if sessions == nil {
		t.Fatalf("expected sessions slice, got nil")
	}

	if _, err := tmux.GetSessionByName("sess-1"); err != nil {
		t.Fatalf("GetSessionByName returned error: %v", err)
	}
}

func TestSessionLifecycleCommands(t *testing.T) {
	tr := newSimpleTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	go func() {
		for range tr.sendC {
			tr.lines <- "%begin 1 1 1"
			tr.lines <- "%end 1 1 1"
		}
	}()

	sess, err := tmux.NewSession(&SessionOptions{Name: "newsess"})
	if err != nil {
		t.Fatalf("NewSession returned error: %v", err)
	}
	if sess == nil {
		t.Fatalf("expected session instance")
	}

	if err := tmux.DetachClient(&DetachClientOptions{TargetSession: "newsess"}); err != nil {
		t.Fatalf("DetachClient returned error: %v", err)
	}
	if err := tmux.SwitchClient(&SwitchClientOptions{TargetSession: "newsess"}); err != nil {
		t.Fatalf("SwitchClient returned error: %v", err)
	}
	if err := tmux.KillServer(); err != nil {
		t.Fatalf("KillServer returned error: %v", err)
	}

	tr.sendMu.Lock()
	defer tr.sendMu.Unlock()
	joined := strings.Join(tr.sent, "\n")
	if !strings.Contains(joined, "new-session") || !strings.Contains(joined, "detach-client") || !strings.Contains(joined, "switch-client") {
		t.Fatalf("expected session commands in output: %s", joined)
	}
}

func TestSessionAttachDetachHelpers(t *testing.T) {
	stubTmuxInteractive(t, func(string, []string, string, []string, io.Reader, io.Writer, io.Writer) error { return nil })
	tr := newSimpleTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	session := &Session{Id: "$1", Name: "sess", tmux: tmux}

	go func() {
		for range tr.sendC {
			tr.lines <- "%begin 1 1 1"
			tr.lines <- "%end 1 1 1"
		}
	}()

	if err := session.AttachSession(nil); err != nil {
		t.Fatalf("AttachSession returned error: %v", err)
	}
	if err := session.Attach(); err != nil {
		t.Fatalf("Attach returned error: %v", err)
	}
	if err := session.Detach(); err != nil {
		t.Fatalf("Detach returned error: %v", err)
	}
	if err := session.Kill(); err != nil {
		t.Fatalf("Kill returned error: %v", err)
	}
	if err := session.Rename("new"); err != nil {
		t.Fatalf("Rename returned error: %v", err)
	}
	if session.Name != "new" {
		t.Fatalf("expected session name to update after rename, got %q", session.Name)
	}

	tr.sendMu.Lock()
	defer tr.sendMu.Unlock()
	joined := strings.Join(tr.sent, "\n")
	for _, want := range []string{
		"detach-client -s $1",
		"kill-session -t $1",
		"rename-session -t $1 new",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected command %q in output: %s", want, joined)
		}
	}
}

func TestSessionHelpersFallbackToNameWhenIdMissing(t *testing.T) {
	stubTmuxInteractive(t, func(string, []string, string, []string, io.Reader, io.Writer, io.Writer) error { return nil })
	tr := newSimpleTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	session := &Session{Name: "sess", tmux: tmux}

	go func() {
		for range tr.sendC {
			tr.lines <- "%begin 1 1 1"
			tr.lines <- "%end 1 1 1"
		}
	}()

	if err := session.AttachSession(nil); err != nil {
		t.Fatalf("AttachSession returned error: %v", err)
	}
	if err := session.Detach(); err != nil {
		t.Fatalf("Detach returned error: %v", err)
	}
	if err := session.Kill(); err != nil {
		t.Fatalf("Kill returned error: %v", err)
	}

	tr.sendMu.Lock()
	defer tr.sendMu.Unlock()
	joined := strings.Join(tr.sent, "\n")
	for _, want := range []string{
		"detach-client -s sess",
		"kill-session -t sess",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected command %q in output: %s", want, joined)
		}
	}
}

func TestSessionOptionHelpersUseSessionIdTarget(t *testing.T) {
	tr := newSimpleTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	session := &Session{Id: "$1", Name: "sess", tmux: tmux}

	go func() {
		for cmd := range tr.sendC {
			tr.lines <- "%begin 1 1 1"
			if strings.Contains(cmd, "show-option") && strings.Contains(cmd, "-v") {
				tr.lines <- "value"
			}
			if strings.Contains(cmd, "show-options") {
				tr.lines <- "@foo bar"
			}
			tr.lines <- "%end 1 1 1"
		}
	}()

	if err := session.SetOption("@foo", "bar"); err != nil {
		t.Fatalf("SetOption returned error: %v", err)
	}
	if _, err := session.Option("@foo"); err != nil {
		t.Fatalf("Option returned error: %v", err)
	}
	if _, err := session.Options(); err != nil {
		t.Fatalf("Options returned error: %v", err)
	}
	if err := session.DeleteOption("@foo"); err != nil {
		t.Fatalf("DeleteOption returned error: %v", err)
	}

	tr.sendMu.Lock()
	defer tr.sendMu.Unlock()
	joined := strings.Join(tr.sent, "\n")
	for _, want := range []string{
		"set-option -t $1 @foo bar",
		"show-option -t $1 -v @foo",
		"show-options -H -t $1",
		"set-option -t $1 -u @foo",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected command %q in output: %s", want, joined)
		}
	}
}

func TestNewSessionQuotesShellCommand(t *testing.T) {
	tr := newSimpleTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	go func() {
		for range tr.sendC {
			tr.lines <- "%begin 1 1 1"
			tr.lines <- formatRecord(variablesOf((*query).sessionVars), map[string]string{varSessionName: "sess-1", varSessionId: "$1", varSessionPath: "/tmp", varSessionWindows: "3"})
			tr.lines <- "%end 1 1 1"
		}
	}()

	_, err := tmux.NewSession(&SessionOptions{
		Name:         "newsess",
		ShellCommand: "printf 'hi'; exec bash",
	})
	if err != nil {
		t.Fatalf("NewSession returned error: %v", err)
	}

	tr.sendMu.Lock()
	defer tr.sendMu.Unlock()
	if len(tr.sent) == 0 {
		t.Fatalf("expected command to be sent")
	}
	cmd := tr.sent[0]
	// shell command must be properly escaped, not raw single-quoted
	if strings.Contains(cmd, "'printf 'hi'; exec bash'") {
		t.Fatalf("shell command has unsafe manual quoting: %q", cmd)
	}
	if !strings.HasSuffix(cmd, "'printf '\\''hi'\\''; exec bash'") {
		t.Fatalf("expected properly escaped shell command at end of: %q", cmd)
	}
}
