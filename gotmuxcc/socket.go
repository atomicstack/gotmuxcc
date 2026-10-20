package gotmuxcc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// tmuxExecCommand runs one tmux command as a plain client, the way gotmux does
// for every call. gotmuxcc only needs it for new-session while no server is
// running, since that is the one command that has to work without a
// control-mode connection to attach to. binary and env are the constructor's
// WithTmuxBinary and WithEnv values: an empty binary means "tmux" on PATH and
// an empty env inherits this process's environment.
var tmuxExecCommand = func(binary string, env []string, socketPath string, args []string) ([]byte, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "tmux"
	}
	full := make([]string, 0, len(args)+2)
	if strings.TrimSpace(socketPath) != "" {
		full = append(full, "-S", socketPath)
	}
	full = append(full, args...)
	cmd := exec.Command(bin, full...)
	if len(env) == 0 {
		env = os.Environ()
	}
	// A plain client refuses to nest inside a tmux pane; the control client
	// is exempt, so only this path needs TMUX cleared.
	cmd.Env = append(append([]string(nil), env...), "TMUX=")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if msg := strings.TrimSpace(string(exitErr.Stderr)); msg != "" {
				return nil, fmt.Errorf("%s: %w", msg, err)
			}
		}
		return nil, err
	}
	return out, nil
}

// newSocket wraps a socket path. The empty path means tmux's default socket
// and has no Socket, as in gotmux. The path is not checked: the control-mode
// handshake is what establishes whether a server answers there.
func newSocket(path string) *Socket {
	if path == "" {
		return nil
	}
	return &Socket{Path: path}
}
