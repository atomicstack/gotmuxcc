package gotmuxcc

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/atomicstack/gotmuxcc/internal/testutil"
)

// TestNewTmuxSpawnsConfiguredBinaryWithoutDiscovery drives the constructor
// through a fake tmux that records every invocation. Opening a connection must
// be exactly one spawn of the configured binary — `tmux -C -N attach-session`
// against the socket — with no list-sessions discovery and no list-clients
// socket validation in front of it, and the configured environment must reach
// the child.
func TestNewTmuxSpawnsConfiguredBinaryWithoutDiscovery(t *testing.T) {
	argvLog := filepath.Join(testutil.TempDir(t), "argv.log")
	fake := writeFakeTmux(t, `
printf '%s\n' "$*" >> "$ARGV_LOG"
case " $* " in
	*" attach-session "*)
		printf '%%begin 1 0 0\n%%end 1 0 0\n'
		cat >/dev/null
		;;
	*)
		echo "unexpected invocation: $*" >&2
		exit 9
		;;
esac
`)

	env := []string{"ARGV_LOG=" + argvLog, "PATH=" + os.Getenv("PATH")}
	tmux, err := NewTmuxWithOptions("/tmp/sock", WithTmuxBinary(fake), WithEnv(env))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	if tmux.Socket == nil || tmux.Socket.Path != "/tmp/sock" {
		t.Fatalf("expected the socket path to be recorded without validating it, got %#v", tmux.Socket)
	}
	data, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatalf("the fake tmux was never run: %v", err)
	}
	invocations := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(invocations) != 1 {
		t.Fatalf("expected exactly one tmux spawn to open the connection, got %d: %q", len(invocations), invocations)
	}
	if want := "-C -N -S /tmp/sock attach-session"; invocations[0] != want {
		t.Fatalf("expected %q, got %q", want, invocations[0])
	}
}

// TestNewSessionExecUsesConfiguredBinaryAndEnv pins that the one-shot
// new-session used while no server is running honours the same options as the
// control-mode connection, so a client pointed at a particular tmux build never
// starts a server with a different one.
func TestNewSessionExecUsesConfiguredBinaryAndEnv(t *testing.T) {
	var gotBinary string
	var gotEnv []string
	stubTmuxExec(t, func(binary string, env []string, _ string, args []string) ([]byte, error) {
		gotBinary, gotEnv = binary, env
		for i, arg := range args {
			if arg == "-F" && i+1 < len(args) {
				return []byte(fillFormat(args[i+1], map[string]string{"session_id": "$1", "session_name": "first"}) + "\n"), nil
			}
		}
		return nil, errors.New("no -F format in new-session args")
	})
	dialer := &lazyDialer{next: func(int) (controlTransport, error) { return nil, ErrNoServer }}
	env := []string{"PATH=/nonexistent", "TMUX_TMPDIR=/tmp/elsewhere"}

	tmux, err := NewTmuxWithOptions("/tmp/sock", WithDialer(dialer), WithTmuxBinary("/opt/tmux/bin/tmux"), WithEnv(env))
	if err != nil {
		t.Fatalf("NewTmuxWithOptions returned error: %v", err)
	}
	defer tmux.Close()

	if _, err := tmux.NewSession(&SessionOptions{Name: "first"}); err != nil {
		t.Fatalf("NewSession returned error: %v", err)
	}
	if gotBinary != "/opt/tmux/bin/tmux" {
		t.Fatalf("new-session must run the configured binary, got %q", gotBinary)
	}
	if !reflect.DeepEqual(gotEnv, env) {
		t.Fatalf("new-session must run with the configured environment, got %q", gotEnv)
	}
}

// writeFakeTmux writes an executable sh script standing in for the tmux
// binary and returns its path.
func writeFakeTmux(t testing.TB, script string) string {
	t.Helper()
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "fake_tmux.sh")
	content := []byte("#!/bin/sh\n" + script + "\n")
	if err := os.WriteFile(path, content, 0o755); err != nil {
		t.Fatalf("failed to write fake tmux: %v", err)
	}
	return path
}
