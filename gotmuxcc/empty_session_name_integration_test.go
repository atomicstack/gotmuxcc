//go:build integration
// +build integration

package gotmuxcc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atomicstack/gotmuxcc/internal/testutil"
)

// TestSessionWithEmptyName covers a session whose name is the empty string,
// which tmux allows. The control client must attach to a server that has only
// that session, list it, and keep working alongside it.
func TestSessionWithEmptyName(t *testing.T) {
	if os.Getenv("GOTMUXCC_INTEGRATION") == "" {
		t.Skip("skipping tmux integration tests; set GOTMUXCC_INTEGRATION=1 to enable")
	}
	t.Setenv("TMUX", "")

	tmuxBin := requireTmux(t)
	dir := testutil.TempDir(t)
	socketPath := filepath.Join(dir, "tmux.sock")

	cmd := exec.Command(tmuxBin, "-S", socketPath, "-f", "/dev/null", "new-session", "-d", "-s", "")
	cmd.Env = append(os.Environ(), fmt.Sprintf("TMUX_TMPDIR=%s", dir), "TMUX=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("this tmux does not accept an empty session name: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	t.Cleanup(func() {
		_ = exec.Command(tmuxBin, "-S", socketPath, "kill-server").Run()
	})

	tmux, err := NewTmuxWithOptions(socketPath)
	if err != nil {
		t.Fatalf("NewTmux could not attach to a server whose only session has an empty name: %v", err)
	}
	t.Cleanup(func() { _ = tmux.Close() })

	sessions, err := tmux.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].Name != "" || sessions[0].Id == "" {
		t.Fatalf("expected the one empty-named session, got %#v", sessions)
	}
	unnamed := sessions[0]

	windows, err := unnamed.ListWindows()
	if err != nil || len(windows) != 1 {
		t.Fatalf("ListWindows on the empty-named session: %v (%d windows)", err, len(windows))
	}
	panes, err := tmux.ListAllPanes()
	if err != nil || len(panes) != 1 || panes[0].SessionName != "" {
		t.Fatalf("ListAllPanes with an empty-named session: %v %#v", err, panes)
	}

	other, err := tmux.NewSession(&SessionOptions{Name: "named"})
	if err != nil {
		t.Fatalf("NewSession alongside the empty-named session: %v", err)
	}
	sessions, err = tmux.ListSessions()
	if err != nil || len(sessions) != 2 {
		t.Fatalf("expected two sessions, got %#v err=%v", sessions, err)
	}
	if err := other.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if err := unnamed.Rename("now named"); err != nil {
		t.Fatalf("Rename of the empty-named session: %v", err)
	}
	sessions, err = tmux.ListSessions()
	if err != nil || len(sessions) != 1 || sessions[0].Name != "now named" || sessions[0].Id != unnamed.Id {
		t.Fatalf("expected the renamed session, got %#v err=%v", sessions, err)
	}
}
