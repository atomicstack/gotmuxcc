//go:build integration
// +build integration

package gotmuxcc

import "testing"

// tmux format-expands the name argument of rename-session, rename-window,
// select-pane -T, new-session -s and new-window -n, so "#S", "#{...}",
// "#(...)" and a trailing "#" are rewritten before the name is stored. A name
// handed to gotmuxcc must be stored as given.

func TestNamesAreStoredLiterally(t *testing.T) {
	tmux := newTestTmux(t)

	const (
		sessionName = "s #S #{session_id} #(echo x) h#"
		renamedTo   = "r #S #{session_id} ## h#"
		windowName  = "w #S #{pane_id} C#"
		rewindowed  = "rw #T #{window_id} ## C#"
		paneTitle   = "pt #{pane_id} #S p#"
		paneTitle2  = "pt2 #{pane_id} #S p#"
		plainName   = "issue #123 c# notes"
	)

	session, err := tmux.NewSession(&SessionOptions{Name: sessionName})
	skipIfUnsupported(t, err)
	if session.Name != sessionName {
		t.Errorf("NewSession: returned name %q, want %q", session.Name, sessionName)
	}

	window, err := session.NewWindow(&NewWindowOptions{WindowName: windowName})
	skipIfUnsupported(t, err)
	if window.Name != windowName {
		t.Errorf("NewWindow: returned name %q, want %q", window.Name, windowName)
	}

	if err := window.Rename(rewindowed); err != nil {
		t.Fatalf("Window.Rename: %v", err)
	}
	if got := windowNameOf(t, session, window.Id); got != rewindowed {
		t.Errorf("Window.Rename: tmux stored %q, want %q", got, rewindowed)
	}

	if err := window.Rename(plainName); err != nil {
		t.Fatalf("Window.Rename: %v", err)
	}
	if got := windowNameOf(t, session, window.Id); got != plainName {
		t.Errorf("Window.Rename: tmux stored %q, want %q", got, plainName)
	}

	panes, err := window.ListPanes()
	if err != nil || len(panes) == 0 {
		t.Fatalf("ListPanes: %v (%d panes)", err, len(panes))
	}
	pane := panes[0]

	if err := pane.Rename(paneTitle); err != nil {
		t.Fatalf("Pane.Rename: %v", err)
	}
	if got := paneTitleOf(t, window, pane.Id); got != paneTitle {
		t.Errorf("Pane.Rename: tmux stored %q, want %q", got, paneTitle)
	}

	if err := tmux.RenamePane(pane.Id, paneTitle2); err != nil {
		t.Fatalf("Tmux.RenamePane: %v", err)
	}
	if got := paneTitleOf(t, window, pane.Id); got != paneTitle2 {
		t.Errorf("Tmux.RenamePane: tmux stored %q, want %q", got, paneTitle2)
	}

	if err := session.Rename(renamedTo); err != nil {
		t.Fatalf("Session.Rename: %v", err)
	}
	sessions, err := tmux.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	var stored string
	for _, s := range sessions {
		if s.Id == session.Id {
			stored = s.Name
		}
	}
	if stored != renamedTo {
		t.Errorf("Session.Rename: tmux stored %q, want %q", stored, renamedTo)
	}
	if session.Name != stored {
		t.Errorf("Session.Rename: struct holds %q but tmux stored %q", session.Name, stored)
	}
}

func windowNameOf(t *testing.T, s *Session, id string) string {
	t.Helper()
	windows, err := s.ListWindows()
	if err != nil {
		t.Fatalf("ListWindows: %v", err)
	}
	for _, w := range windows {
		if w.Id == id {
			return w.Name
		}
	}
	t.Fatalf("window %s not found", id)
	return ""
}

func paneTitleOf(t *testing.T, w *Window, id string) string {
	t.Helper()
	panes, err := w.ListPanes()
	if err != nil {
		t.Fatalf("ListPanes: %v", err)
	}
	for _, p := range panes {
		if p.Id == id {
			return p.Title
		}
	}
	t.Fatalf("pane %s not found", id)
	return ""
}
