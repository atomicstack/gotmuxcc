package control

import (
	"context"
	"testing"
)

// TestNewNeverStartsAServer pins that the control client is launched with -N
// (CLIENT_NOSTARTSERVER): attach-session carries CMD_STARTSERVER, so without
// it a client that finds no server would start one, source the user's
// configuration, fail with "no sessions" and leave the server to exit on its
// own. -N must precede the command word, so it is placed before ExtraArgs.
func TestNewNeverStartsAServer(t *testing.T) {
	path := writeFakeTmux(t, "sleep 5")
	tr, err := New(context.Background(), Config{TmuxBinary: path, ExtraArgs: []string{"attach-session"}})
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}
	defer tr.Close()

	args := tr.cmd.Args[1:]
	flagAt, cmdAt := -1, -1
	for i, arg := range args {
		switch arg {
		case "-N":
			flagAt = i
		case "attach-session":
			cmdAt = i
		}
	}
	if flagAt < 0 {
		t.Fatalf("expected -N in the tmux arguments, got %v", args)
	}
	if cmdAt < 0 || flagAt > cmdAt {
		t.Fatalf("-N must come before the command word, got %v", args)
	}
}
