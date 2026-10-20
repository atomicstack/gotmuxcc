package gotmuxcc

import (
	"context"
	"errors"
	"fmt"

	"github.com/atomicstack/gotmuxcc/internal/control"
)

// ErrNoServer reports that no tmux server is running on the client's socket.
//
// gotmuxcc never starts a tmux server on its own: a control-mode client has to
// attach to an existing session to stay alive, and the only way to conjure one
// on an empty server is to create a session the user did not ask for. The
// control client therefore runs with -N, which makes starting a server
// impossible; when there is nothing to attach to, tmux says so and exits, the
// constructor returns a client without a connection, and commands wrap this
// error until a session exists. NewSession is the exception: it starts the
// server exactly as plain tmux would, after which the client connects lazily.
// Use errors.Is to test for it.
var ErrNoServer = errors.New("gotmuxcc: no tmux server running")

// newControlTransport opens the control-mode connection: `tmux -C -N
// attach-session`, which attaches to the most recently used session
// (cmd_find_best_session) and never starts a server. There is no discovery
// step and nothing else is executed. With no server, tmux reports it on
// stderr and exits; with a server but no sessions, attach-session fails
// inside the handshake block. awaitHandshake turns either into ErrNoServer.
func newControlTransport(ctx context.Context, binary string, env []string, socketPath string) (controlTransport, error) {
	cfg := control.Config{
		TmuxBinary: binary,
		SocketPath: socketPath,
		ExtraArgs:  []string{"attach-session"},
		Env:        env,
	}
	transport, err := control.New(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("gotmuxcc: failed to establish control transport: %w", err)
	}
	return transport, nil
}
