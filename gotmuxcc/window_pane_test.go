package gotmuxcc

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func newAutoTransport() *simpleTransport {
	tr := newSimpleTransport()
	go func() {
		for range tr.sendC {
			tr.lines <- "%begin 1 1 1"
			tr.lines <- "%end 1 1 1"
		}
	}()
	return tr
}

type scriptedResponse struct {
	match string
	lines []string
}

// scriptedTransport answers each command with the next scripted response. A
// response is delivered by a goroutine so Send never blocks; Close stops those
// responders and waits for them before closing lines, as closing under a
// sender would race or panic.
type scriptedTransport struct {
	responses []scriptedResponse
	index     int

	lines chan string
	done  chan error
	quit  chan struct{}

	mu         sync.Mutex
	sent       []string
	closing    bool
	responders sync.WaitGroup
	// lastReply is closed when the most recently scripted reply has been
	// written. tmux answers commands in the order it received them, so each
	// reply waits for the one before it; the client sends some commands
	// without waiting for their replies.
	lastReply chan struct{}

	closeOnce sync.Once
}

func newScriptedTransport(responses []scriptedResponse) *scriptedTransport {
	return &scriptedTransport{
		responses: responses,
		lines:     make(chan string, 64),
		done:      make(chan error, 1),
		quit:      make(chan struct{}),
	}
}

func (s *scriptedTransport) Send(cmd string) error {
	s.mu.Lock()
	s.sent = append(s.sent, cmd)
	if s.closing {
		s.mu.Unlock()
		return errors.New("transport closed")
	}
	if s.index >= len(s.responses) {
		s.mu.Unlock()
		return fmt.Errorf("unexpected command: %s", cmd)
	}
	resp := s.responses[s.index]
	s.index++
	if resp.match != "" && !strings.Contains(cmd, resp.match) {
		s.mu.Unlock()
		return fmt.Errorf("unexpected command %q (expected %q)", cmd, resp.match)
	}
	s.responders.Add(1)
	previous, written := s.lastReply, make(chan struct{})
	s.lastReply = written
	s.mu.Unlock()

	go func(lines []string) {
		defer s.responders.Done()
		defer close(written)
		if previous != nil {
			select {
			case <-previous:
			case <-s.quit:
				return
			}
		}
		for _, line := range lines {
			select {
			case s.lines <- line:
			case <-s.quit:
				return
			}
		}
	}(append([]string(nil), resp.lines...))

	return nil
}

func (s *scriptedTransport) Lines() <-chan string { return s.lines }

func (s *scriptedTransport) Done() <-chan error { return s.done }

func (s *scriptedTransport) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closing = true
		s.mu.Unlock()
		close(s.quit)
		s.responders.Wait()
		close(s.lines)
		close(s.done)
	})
	return nil
}

func formatRecord(vars []string, overrides map[string]string) string {
	var b strings.Builder
	for _, key := range vars {
		b.WriteString(tmuxQuote(overrides[key]))
		b.WriteByte('|')
	}
	return b.String()
}

func TestWindowCommands(t *testing.T) {
	tr := newAutoTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	if _, err := tmux.ListAllWindows(); err != nil {
		t.Fatalf("ListAllWindows error: %v", err)
	}
	if _, err := tmux.GetWindowById("@1"); err != nil {
		t.Fatalf("GetWindowById error: %v", err)
	}

	session := &Session{Name: "sess", tmux: tmux}
	if _, err := session.ListWindows(); err != nil {
		t.Fatalf("ListWindows error: %v", err)
	}

	window := &Window{Id: "@1", tmux: tmux}
	if err := window.Kill(); err != nil {
		t.Fatalf("Kill error: %v", err)
	}
	if err := window.Rename("new"); err != nil {
		t.Fatalf("Rename error: %v", err)
	}
	if err := window.Select(); err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if err := window.SelectLayout(WindowLayoutEvenHorizontal); err != nil {
		t.Fatalf("SelectLayout error: %v", err)
	}
	if err := window.Move("sess", 1); err != nil {
		t.Fatalf("Move error: %v", err)
	}

	tr.sendMu.Lock()
	joined := strings.Join(tr.sent, "\n")
	tr.sendMu.Unlock()
	if !strings.Contains(joined, "list-windows") || !strings.Contains(joined, "kill-window") || !strings.Contains(joined, "rename-window") {
		t.Fatalf("expected window commands in log: %s", joined)
	}
}

func TestPaneCommands(t *testing.T) {
	tr := newAutoTransport()
	tmux := &Tmux{transport: tr}
	tmux.router = newRouterWithInit(tr, false)
	defer tmux.Close()

	if _, err := tmux.ListAllPanes(); err != nil {
		t.Fatalf("ListAllPanes error: %v", err)
	}
	if _, err := tmux.GetPaneById("%1"); err != nil {
		t.Fatalf("GetPaneById error: %v", err)
	}

	window := &Window{Id: "@1", tmux: tmux}
	if _, err := window.ListPanes(); err != nil {
		t.Fatalf("ListPanes error: %v", err)
	}

	pane := &Pane{Id: "%1", tmux: tmux}
	if err := pane.SendKeys("ls"); err != nil {
		t.Fatalf("SendKeys error: %v", err)
	}
	if err := pane.Kill(); err != nil {
		t.Fatalf("Kill error: %v", err)
	}
	if err := pane.SelectPane(nil); err != nil {
		t.Fatalf("SelectPane error: %v", err)
	}
	if err := pane.SplitWindow(nil); err != nil {
		t.Fatalf("SplitWindow error: %v", err)
	}
	if err := pane.ChooseTree(nil); err != nil {
		t.Fatalf("ChooseTree error: %v", err)
	}
	if _, err := pane.Capture(); err != nil {
		t.Fatalf("Capture error: %v", err)
	}

	tr.sendMu.Lock()
	joined := strings.Join(tr.sent, "\n")
	tr.sendMu.Unlock()
	if !strings.Contains(joined, "send-keys") || !strings.Contains(joined, "split-window") || !strings.Contains(joined, "choose-tree") {
		t.Fatalf("expected pane commands in log: %s", joined)
	}
}
