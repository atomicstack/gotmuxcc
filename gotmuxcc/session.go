package gotmuxcc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

func (q *query) sessionVars() *query {
	return q.vars(
		varSessionActivity,
		varSessionAlerts,
		varSessionAttached,
		varSessionAttachedList,
		varSessionCreated,
		varSessionFormat,
		varSessionGroup,
		varSessionGroupAttached,
		varSessionGroupAttachedList,
		varSessionGroupList,
		varSessionGroupManyAttached,
		varSessionGroupSize,
		varSessionGrouped,
		varSessionId,
		varSessionLastAttached,
		varSessionManyAttached,
		varSessionMarked,
		varSessionName,
		varSessionPath,
		varSessionStack,
		varSessionWindows,
	)
}

func (r queryResult) toSession(t *Tmux) *Session {
	session := &Session{
		Activity:          r.get(varSessionActivity),
		Alerts:            r.get(varSessionAlerts),
		Attached:          atoi(r.get(varSessionAttached)),
		AttachedList:      parseList(r.get(varSessionAttachedList)),
		Created:           r.get(varSessionCreated),
		Format:            isOne(r.get(varSessionFormat)),
		Group:             r.get(varSessionGroup),
		GroupAttached:     atoi(r.get(varSessionGroupAttached)),
		GroupAttachedList: parseList(r.get(varSessionGroupAttachedList)),
		GroupList:         parseList(r.get(varSessionGroupList)),
		GroupManyAttached: isOne(r.get(varSessionGroupManyAttached)),
		GroupSize:         atoi(r.get(varSessionGroupSize)),
		Grouped:           isOne(r.get(varSessionGrouped)),
		Id:                r.get(varSessionId),
		LastAttached:      r.get(varSessionLastAttached),
		ManyAttached:      isOne(r.get(varSessionManyAttached)),
		Marked:            isOne(r.get(varSessionMarked)),
		Name:              r.get(varSessionName),
		Path:              r.get(varSessionPath),
		Stack:             r.get(varSessionStack),
		Windows:           atoi(r.get(varSessionWindows)),
		tmux:              t,
	}
	return session
}

func (s *Session) target() string {
	if s == nil {
		return ""
	}
	if id := strings.TrimSpace(s.Id); id != "" {
		return id
	}
	return strings.TrimSpace(s.Name)
}

func (s *Session) targetWithWindowIndex(idx int) string {
	return fmt.Sprintf("%s:%d", s.target(), idx)
}

// ListSessions returns all tmux sessions.
func (t *Tmux) ListSessions() ([]*Session, error) {
	return t.ListSessionsContext(context.Background())
}

// ListSessionsContext is ListSessions with cancellation. If ctx is done before
// tmux replies the call returns ctx.Err(); the command itself has already been
// written to tmux and simply has its reply discarded.
func (t *Tmux) ListSessionsContext(ctx context.Context) ([]*Session, error) {
	q := t.query().
		cmd("list-sessions").
		sessionVars()
	sessions, err := listAs(ctx, q, queryResult.toSession)
	if errors.Is(err, ErrNoServer) {
		// No server means no sessions, which is an answer rather than a
		// failure.
		return []*Session{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}
	return sessions, nil
}

// HasSession returns true if the session exists.
func (t *Tmux) HasSession(name string) bool {
	_, err := t.query().
		cmd("has-session").
		fargs("-t", name).
		run()
	return err == nil
}

// GetSessionByName retrieves a session by its name.
func (t *Tmux) GetSessionByName(name string) (*Session, error) {
	sessions, err := t.ListSessions()
	if err != nil {
		return nil, fmt.Errorf("failed to get session by name: %w", err)
	}

	return findBy(sessions, func(s *Session) bool { return s.Name == name }), nil
}

// Session is an alias for GetSessionByName.
func (t *Tmux) Session(name string) (*Session, error) {
	return t.GetSessionByName(name)
}

// SessionOptions customises new session creation (defined in types.go).

// NewSession creates a new tmux session.
func (t *Tmux) NewSession(op *SessionOptions) (*Session, error) {
	q := t.query().
		cmd("new-session").
		fargs("-d", "-P").
		sessionVars()

	if op != nil {
		if op.Name != "" {
			if !checkSessionName(op.Name) {
				return nil, errors.New("invalid tmux session name")
			}
			q.fargs("-s", literalName(op.Name))
		}
		if op.StartDirectory != "" {
			q.fargs("-c", op.StartDirectory)
		}
		if op.Width != 0 {
			q.fargs("-x", fmt.Sprintf("%d", op.Width))
		}
		if op.Height != 0 {
			q.fargs("-y", fmt.Sprintf("%d", op.Height))
		}
		if op.ShellCommand != "" {
			q.pargs(op.ShellCommand)
		}
	}

	output, err := q.run()
	if errors.Is(err, ErrNoServer) {
		// Nothing to attach to yet: start the server the way plain tmux
		// would. The next command connects to it.
		output, err = q.runExec()
	}
	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}

	record, err := output.one()
	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	return record.toSession(t), nil
}

// New creates a session with default options.
func (t *Tmux) New() (*Session, error) {
	return t.NewSession(nil)
}

// DetachClientOptions control detach behaviour (defined in types.go).

// DetachClient detaches the specified client or session.
func (t *Tmux) DetachClient(op *DetachClientOptions) error {
	q := t.query().
		cmd("detach-client")

	if op != nil {
		if op.TargetClient != "" {
			q.fargs("-t", op.TargetClient)
		} else if op.TargetSession != "" {
			q.fargs("-s", op.TargetSession)
		}
	}

	if _, err := q.run(); err != nil {
		return fmt.Errorf("failed to detach client: %w", err)
	}

	return nil
}

// SwitchClientOptions control switch behaviour (defined in types.go).

// SwitchClient switches a client to a target session.
func (t *Tmux) SwitchClient(op *SwitchClientOptions) error {
	q := t.query().
		cmd("switch-client")

	if op != nil {
		if op.TargetClient != "" {
			q.fargs("-c", op.TargetClient)
		}
		if op.TargetSession != "" {
			q.fargs("-t", op.TargetSession)
		}
	}

	if _, err := q.run(); err != nil {
		return fmt.Errorf("failed to switch client: %w", err)
	}

	return nil
}

// KillServer terminates the tmux server.
func (t *Tmux) KillServer() error {
	if _, err := t.query().cmd("kill-server").run(); err != nil {
		return fmt.Errorf("failed to kill server: %w", err)
	}
	return nil
}

// ListClients returns clients attached to this session.
func (s *Session) ListClients() ([]*Client, error) {
	clients, err := s.tmux.ListClients()
	if err != nil {
		return nil, err
	}

	filtered := make([]*Client, 0, len(clients))
	for _, client := range clients {
		if client.Session == s.Name {
			filtered = append(filtered, client)
		}
	}

	return filtered, nil
}

// AttachSessionOptions customise attachment (defined in types.go).

// AttachSession attaches this process's terminal to the session, as gotmux
// does: it runs `tmux attach-session` with stdin, stdout and stderr wired to
// the terminal — or to op.Output and op.Error when set — and blocks until that
// client detaches. The control connection is not involved; its own session is
// not what the caller is asking to attach. Inside a tmux pane tmux itself
// refuses to nest unless TMUX is unset.
func (s *Session) AttachSession(op *AttachSessionOptions) error {
	args := []string{"attach-session", "-t", s.target()}
	var stdout, stderr io.Writer = os.Stdout, os.Stderr
	if op != nil {
		if op.DetachClients {
			args = append(args, "-d")
		}
		if op.WorkingDir != "" {
			args = append(args, "-c", op.WorkingDir)
		}
		if op.Output != nil {
			stdout = op.Output
		}
		if op.Error != nil {
			stderr = op.Error
		}
	}
	t := s.tmux
	if err := tmuxRunInteractive(t.dial.tmuxBinary, t.dial.env, t.socketPath, args, os.Stdin, stdout, stderr); err != nil {
		return fmt.Errorf("failed to attach session: %w", err)
	}
	return nil
}

// Attach attaches with default options.
func (s *Session) Attach() error {
	return s.AttachSession(nil)
}

// Detach detaches all clients from this session.
func (s *Session) Detach() error {
	_, err := s.tmux.query().
		cmd("detach-client").
		fargs("-s", s.target()).
		run()
	if err != nil {
		return fmt.Errorf("failed to detach session: %w", err)
	}
	return nil
}

// Kill terminates the session.
func (s *Session) Kill() error {
	_, err := s.tmux.query().
		cmd("kill-session").
		fargs("-t", s.target()).
		run()
	if err != nil {
		return fmt.Errorf("failed to kill session: %w", err)
	}
	return nil
}

// Rename renames the session. The name is taken literally: tmux formats in
// it ("#S", "#{...}") are not expanded.
func (s *Session) Rename(name string) error {
	_, err := s.tmux.query().
		cmd("rename-session").
		fargs("-t", s.target()).
		pargs(literalName(name)).
		run()
	if err != nil {
		return fmt.Errorf("failed to rename session: %w", err)
	}
	s.Name = name
	return nil
}

// SetOption sets a session-scoped option.
func (s *Session) SetOption(key, value string) error {
	return s.tmux.SetOption(s.target(), key, value, "")
}

// Option retrieves a session option value.
func (s *Session) Option(key string) (*Option, error) {
	return s.tmux.Option(s.target(), key, "")
}

// Options lists all session options.
func (s *Session) Options() ([]*Option, error) {
	return s.tmux.Options(s.target(), "")
}

// DeleteOption removes a session option.
func (s *Session) DeleteOption(key string) error {
	return s.tmux.DeleteOption(s.target(), key, "")
}
