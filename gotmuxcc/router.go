package gotmuxcc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/atomicstack/gotmuxcc/internal/trace"
)

var (
	// ErrClosed reports that the client has been closed. Commands issued after
	// Close, and commands still in flight when Close ran, return it; use
	// errors.Is to test for it.
	ErrClosed          = errors.New("gotmuxcc: client closed")
	errEmptyCommand    = errors.New("gotmuxcc: empty command")
	errUnexpectedBegin = errors.New("gotmuxcc: unexpected %begin without pending request")
	errUnexpectedEnd   = errors.New("gotmuxcc: unexpected %end without matching request")
	errUnexpectedError = errors.New("gotmuxcc: unexpected %error without matching request")

	// ErrTransportClosed indicates the underlying control transport terminated.
	ErrTransportClosed = errors.New("gotmuxcc: control transport closed")

	// ErrServerExit indicates the tmux server sent a %exit notification.
	ErrServerExit = errors.New("gotmuxcc: server sent %exit")
)

// transportExitGrace bounds how long readLoop waits for Done after Lines has
// closed, and how long observeDone waits for Lines to drain after Done. Every
// transport closes Lines and then signals Done once its process is reaped, so
// either bound only fires for one that breaks that contract.
const transportExitGrace = 5 * time.Second

// controlGuardFlags is the flags field tmux writes on the %begin/%end/%error
// guards of commands typed by this control client.
const controlGuardFlags = "1"

// Sentinel command labels for guard blocks that belong to no queued request.
const (
	// initialCommandLabel marks the implicit block tmux emits for the
	// attach-session or new-session on its own command line.
	initialCommandLabel = "(initial)"
	// unsolicitedCommandLabel marks a block tmux emitted for a command this
	// client did not type — in practice a hook, which tmux runs by inserting
	// it into this client's own command queue.
	unsolicitedCommandLabel = "(unsolicited)"
)

// Event represents an asynchronous notification emitted by tmux control mode.
type Event struct {
	Name   string   // event name without leading '%'
	Fields []string // whitespace-separated fields following the event name
	Data   string   // raw tail of the line (fields joined with spaces)
	Raw    string   // full raw line including leading '%'
}

type commandResponse struct {
	result commandResult
	err    error
}

type commandRequest struct {
	command string
	reply   chan commandResponse
}

func newCommandRequest(command string) *commandRequest {
	return &commandRequest{
		command: command,
		reply:   make(chan commandResponse, 1),
	}
}

func (cr *commandRequest) complete(res commandResult) {
	cr.reply <- commandResponse{result: res}
}

func (cr *commandRequest) fail(err error) {
	cr.reply <- commandResponse{err: err}
}

func (cr *commandRequest) wait() (commandResult, error) {
	resp := <-cr.reply
	return resp.result, resp.err
}

// waitContext waits for the reply, abandoning it if ctx is done first.
//
// Abandoning is purely caller-side: the command has already been written to
// tmux and cannot be unsent, so the request stays in the router's pending or
// inflight bookkeeping and its eventual reply is discarded. Removing it would
// desynchronise response correlation, which pairs each %begin with pending[0].
// The reply channel is buffered, so the router never blocks writing to it.
func (cr *commandRequest) waitContext(ctx context.Context) (commandResult, error) {
	select {
	case resp := <-cr.reply:
		return resp.result, resp.err
	case <-ctx.Done():
		return commandResult{}, ctx.Err()
	}
}

// commandSubmission transfers a request and its cancellation boundary to the
// router-owned writer. the context lives only for this queued operation.
type commandSubmission struct {
	ctx     context.Context
	request *commandRequest
}

type commandState struct {
	request *commandRequest
	time    string
	number  string
	flags   string
	output  []string
}

type commandResult struct {
	Command string
	Time    string
	Number  string
	Flags   string
	Lines   []string
}

// CommandError is returned when tmux rejects a command. Message is the text
// tmux printed (the body of its %error block), Command the line that was sent
// and Output every line tmux printed before rejecting it. Test for it with
// errors.As; transport and client failures are never CommandErrors.
type CommandError struct {
	Command string
	Message string
	Output  []string
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("tmux error for %q: %s", e.Command, e.Message)
}

type router struct {
	transport controlTransport

	writerOnce  sync.Once
	submissions chan commandSubmission
	writerDone  chan struct{}

	mu       sync.Mutex
	pending  []*commandRequest
	inflight map[string]*commandState
	stack    []string
	err      error

	// initialCmd tracks the implicit %begin/%end pair that tmux emits
	// when a control-mode session starts (from attach-session or
	// new-session passed on the command line). The ready channel is
	// closed once the initial pair has been consumed so that callers
	// can wait for the router to settle before sending commands.
	initialCmd  bool
	initialDone bool
	// initialErr is the error the implicit block ended with, if it failed:
	// attach-session on a server with no sessions reports "no sessions"
	// here and then exits, and the constructor needs that verdict.
	initialErr error
	ready      chan struct{}
	readyOnce  sync.Once

	// sink receives every asynchronous event: the notifications tmux sent
	// outside any command block, plus the router's own diagnostics. It is
	// called from the read loop, sometimes with mu held, and must not block.
	sink       func(Event)
	closedOnce sync.Once
	closed     chan struct{}
	// linesDone is closed once readLoop has consumed everything the transport
	// produced, so observeDone can fail the router with the exit error only
	// after the last lines tmux wrote before exiting have been handled.
	linesDone chan struct{}
}

func newRouter(t controlTransport, sink func(Event)) *router {
	return newRouterWithSink(t, true, sink)
}

func newRouterWithSink(t controlTransport, expectInitial bool, sink func(Event)) *router {
	trace.Printf("router", "new router created transport=%T expectInitial=%v", t, expectInitial)
	r := &router{
		transport:  t,
		sink:       sink,
		inflight:   make(map[string]*commandState),
		closed:     make(chan struct{}),
		ready:      make(chan struct{}),
		linesDone:  make(chan struct{}),
		initialCmd: expectInitial,
	}

	if !expectInitial {
		r.readyOnce.Do(func() { close(r.ready) })
	}

	go r.readLoop()
	go r.observeDone()

	return r
}

func (r *router) observeDone() {
	if r.transport == nil {
		trace.Printf("router", "observeDone transport nil")
		r.failAll(ErrTransportClosed)
		return
	}
	done := r.transport.Done()
	if done == nil {
		trace.Printf("router", "observeDone done channel nil")
		r.failAll(ErrTransportClosed)
		return
	}
	trace.Printf("router", "observeDone waiting for transport done")
	var err error
	select {
	case err = <-done:
	case <-r.closed:
		return
	}
	trace.Printf("router", "observeDone received err=%v", err)
	// Done can arrive while lines tmux wrote on its way out are still
	// buffered — the whole "no sessions" handshake block, for instance. Let
	// readLoop handle them first, so the verdict they carry is recorded
	// rather than discarded by a router that has already failed.
	grace := time.NewTimer(transportExitGrace)
	defer grace.Stop()
	select {
	case <-r.linesDone:
	case <-r.closed:
		return
	case <-grace.C:
		trace.Printf("router", "observeDone: Lines did not close within %s of Done", transportExitGrace)
	}
	if err == nil {
		err = ErrTransportClosed
	}
	r.failAll(err)
}

func (r *router) readLoop() {
	trace.Printf("router", "readLoop starting")
	if r.transport == nil {
		r.failAll(ErrTransportClosed)
		return
	}
	lines := r.transport.Lines()
	if lines == nil {
		trace.Printf("router", "readLoop lines channel nil")
		r.failAll(ErrTransportClosed)
		return
	}
	// keep draining after a terminal error: Done may precede stdout completion,
	// and the transport producer must finish before its subprocess can be reaped.
	for line := range lines {
		r.handleLine(strings.TrimRight(line, "\r\n"))
	}
	close(r.linesDone)
	// stdout is closed, so tmux is exiting. Its exit error follows on Done and
	// carries whatever it wrote to stderr — the text awaitHandshake classifies
	// — so observeDone fails the router with it. Failing here with a generic
	// closure would race that and usually win, since the real transport closes
	// Lines before it signals Done, and the text would be lost.
	grace := time.NewTimer(transportExitGrace)
	defer grace.Stop()
	select {
	case <-r.closed:
	case <-grace.C:
		trace.Printf("router", "readLoop: Done did not follow Lines closing within %s", transportExitGrace)
		r.failAll(ErrTransportClosed)
	}
}

func (r *router) handleLine(line string) {
	if line == "" {
		r.appendOutput("")
		return
	}

	if !strings.HasPrefix(line, "%") {
		r.appendOutput(line)
		return
	}

	// tmux does not escape command output (e.g. capture-pane -p), and since
	// tmux 6db5175e notifications are queued so they can never appear inside
	// an open block. So while a block is open every line is content until the
	// exact closing guard for that block arrives — matching the contract
	// upstream asserts in regress/control-notify-guard.sh. Without this a pane
	// displaying a control-mode transcript could complete, mis-bind or tear
	// down real requests.
	if open, endGuard, errorGuard := r.openBlockGuards(); open {
		switch line {
		case endGuard:
			r.handleEnd(line)
		case errorGuard:
			r.handleError(line)
		default:
			r.appendOutput(line)
		}
		return
	}

	switch {
	case isGuardLine(line, "%begin"):
		r.handleBegin(line)
	case isGuardLine(line, "%end"):
		r.handleEnd(line)
	case isGuardLine(line, "%error"):
		r.handleError(line)
	case isGuardLine(line, "%exit"):
		// %exit is written by the client process after proc_loop returns
		// (client.c), so it can only legitimately arrive at depth 0.
		r.handleExit(line)
	default:
		r.emitEvent(parseEvent(line))
	}
}

// openBlockGuards reports whether a %begin block is currently open and, if so,
// the exact %end and %error lines that close it. tmux writes the closing guard
// with the same (time, number, flags) triple as the opening one, so matching on
// the command number alone would let colliding pane content close the block.
func (r *router) openBlockGuards() (open bool, endGuard, errorGuard string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.stack) == 0 {
		return false, "", ""
	}

	state := r.inflight[r.stack[len(r.stack)-1]]
	if state == nil {
		// The block is open but its state is gone; nothing can close it, so
		// treat every line as output rather than guessing.
		return true, "", ""
	}

	fields := " " + state.time + " " + state.number + " " + state.flags
	return true, "%end" + fields, "%error" + fields
}

// isGuardLine reports whether line is the guard keyword on its own or followed
// by a space. tmux emits guards from a single
// xasprintf(&line, "%%%s %ld %u %d", ...) in control_write_guard, so a prefix
// match would also accept notifications such as %beginning or %exited.
func isGuardLine(line, keyword string) bool {
	return line == keyword || strings.HasPrefix(line, keyword+" ")
}

func (r *router) handleBegin(line string) {
	timeStr, number, flags, err := parseFrame(line, "%begin")
	if err != nil {
		r.emitEvent(eventForError("malformed-begin", line, err))
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return
	}

	// tmux sets the guard flags field from
	// !!(state->flags & CMDQ_STATE_CONTROL) (cmd-queue.c), and
	// CMDQ_STATE_CONTROL is set in exactly one place: for commands this
	// control client typed on its own stdin (control.c, control_read_callback).
	// Every other block carries 0 — the implicit one for the
	// attach-session/new-session on tmux's own command line, and every command
	// a hook runs, which tmux inserts into this client's queue and guards like
	// any other. None of them may be paired with a queued request: doing so
	// hands that request the hook's output and leaves every later reply off by
	// one. Track them instead, so the body and closing guard are consumed as
	// that block's own output rather than surfacing as orphan noise.
	awaitingInitial := r.initialCmd && !r.initialDone
	if awaitingInitial && (flags != controlGuardFlags || len(r.pending) == 0) {
		trace.Printf("router", "begin <- #%s (initial command)", number)
		r.inflight[number] = &commandState{
			request: newCommandRequest(initialCommandLabel),
			time:    timeStr,
			number:  number,
			flags:   flags,
		}
		r.stack = append(r.stack, number)
		return
	}

	if flags != controlGuardFlags {
		trace.Printf("router", "begin <- #%s (unsolicited, flags=%s)", number, flags)
		r.inflight[number] = &commandState{
			request: newCommandRequest(unsolicitedCommandLabel),
			time:    timeStr,
			number:  number,
			flags:   flags,
		}
		r.stack = append(r.stack, number)
		return
	}

	if len(r.pending) == 0 {
		r.emitEventLocked(eventForError("unexpected-begin", line, errUnexpectedBegin))
		return
	}

	req := r.pending[0]
	r.pending = r.pending[1:]

	state := &commandState{
		request: req,
		time:    timeStr,
		number:  number,
		flags:   flags,
	}
	r.inflight[number] = state
	r.stack = append(r.stack, number)
	trace.Printf("router", "begin <- #%s time=%s flags=%s command=%s", number, timeStr, flags, trace.FormatControlCommand(req.command))
}

func (r *router) handleEnd(line string) {
	timeStr, number, flags, err := parseFrame(line, "%end")
	if err != nil {
		r.emitEvent(eventForError("malformed-end", line, err))
		return
	}
	r.finishCommand(number, timeStr, flags, nil, "")
}

func (r *router) handleError(line string) {
	timeStr, number, flags, err := parseFrame(line, "%error")
	if err != nil {
		r.emitEvent(eventForError("malformed-error", line, err))
		return
	}

	// tmux writes error text as output lines between %begin and %error
	// (via cmdq_error → cmdq_print), not in the %error frame itself.
	// Extract the accumulated output as the error message.
	r.mu.Lock()
	msg := ""
	if state := r.inflight[number]; state != nil && len(state.output) > 0 {
		msg = strings.Join(state.output, "\n")
	}
	r.mu.Unlock()

	if msg == "" {
		msg = "tmux reported an error"
	}
	r.finishCommand(number, timeStr, flags, errors.New(msg), msg)
}

func (r *router) handleExit(line string) {
	reason := ""
	if trimmed := strings.TrimPrefix(line, "%exit"); len(trimmed) > 0 {
		reason = strings.TrimSpace(trimmed)
	}
	trace.Printf("router", "exit <- reason=%q", reason)

	// Emit the exit event before shutting down so callers can observe it.
	r.emitEvent(parseEvent(line))

	// Fail all pending/inflight commands with an ExitError.
	r.failAll(&ExitError{Reason: reason})
}

// ExitError is returned when tmux sends a %exit notification. The Reason
// field contains the optional reason string from the notification.
type ExitError struct {
	Reason string
}

func (e *ExitError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("gotmuxcc: server sent %%exit: %s", e.Reason)
	}
	return ErrServerExit.Error()
}

// Is reports whether target matches ErrServerExit.
func (e *ExitError) Is(target error) bool {
	return target == ErrServerExit
}

func (r *router) appendOutput(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return
	}

	if len(r.stack) == 0 {
		r.emitEventLocked(Event{
			Name:   "orphan-output",
			Fields: []string{line},
			Data:   line,
			Raw:    line,
		})
		trace.Printf("router", "orphan output <- %s", trace.FormatControlLine(line))
		return
	}

	current := r.stack[len(r.stack)-1]
	state := r.inflight[current]
	if state == nil {
		r.emitEventLocked(Event{
			Name:   "unknown-command-output",
			Fields: []string{line},
			Data:   line,
			Raw:    line,
		})
		trace.Printf("router", "unknown output <- #%s %s", current, trace.FormatControlLine(line))
		return
	}

	state.output = append(state.output, line)
}

func (r *router) finishCommand(number, timeStr, flags string, cmdErr error, detail string) {
	var state *commandState
	var isInitial bool
	var isUnsolicited bool

	r.mu.Lock()
	if r.err != nil {
		r.mu.Unlock()
		return
	}

	state = r.inflight[number]
	if state != nil {
		delete(r.inflight, number)
		r.removeFromStack(number)
		switch state.request.command {
		case initialCommandLabel:
			isInitial = true
			r.initialDone = true
			r.initialErr = cmdErr
		case unsolicitedCommandLabel:
			isUnsolicited = true
		}
	}
	pendingCount := len(r.pending)
	inflightCount := len(r.inflight)
	r.mu.Unlock()

	if isInitial {
		trace.Printf("router", "initial command settled #%s", number)
		r.readyOnce.Do(func() { close(r.ready) })
		return
	}

	if isUnsolicited {
		// Nothing is waiting on this block. Its output belonged to a command
		// this client never typed, so it is dropped rather than delivered.
		trace.Printf("router", "unsolicited command settled #%s lines=%d", number, len(state.output))
		return
	}

	if state == nil {
		if cmdErr != nil {
			r.emitEvent(eventForError("unexpected-error", number, errUnexpectedError))
		} else {
			r.emitEvent(eventForError("unexpected-end", number, errUnexpectedEnd))
		}
		trace.Printf("router", "missing state for #%s err=%v (pending=%d inflight=%d)", number, cmdErr, pendingCount, inflightCount)
		return
	}

	result := commandResult{
		Command: state.request.command,
		Time:    state.time,
		Number:  number,
		Flags:   flags,
		Lines:   append([]string(nil), state.output...),
	}

	commandDisplay := trace.FormatControlCommand(state.request.command)
	summary := trace.SummariseControlLines(result.Lines)

	if cmdErr != nil {
		msg := detail
		if msg == "" {
			msg = cmdErr.Error()
		}
		trace.Printf("router", "error <- #%s time=%s flags=%s command=%s msg=%s %s", number, timeStr, flags, commandDisplay, trace.FormatControlLine(msg), summary)
		state.request.fail(&CommandError{
			Command: state.request.command,
			Message: cmdErr.Error(),
			Output:  result.Lines,
		})
		return
	}

	trace.Printf("router", "complete <- #%s time=%s flags=%s command=%s %s", number, timeStr, flags, commandDisplay, summary)
	state.request.complete(result)
}

func (r *router) removeFromStack(number string) {
	if len(r.stack) == 0 {
		return
	}
	// Fast path: most of the time the finished command is the most recent.
	if r.stack[len(r.stack)-1] == number {
		r.stack = r.stack[:len(r.stack)-1]
		return
	}

	for idx, n := range r.stack {
		if n == number {
			r.stack = append(r.stack[:idx], r.stack[idx+1:]...)
			trace.Printf("router", "removeFromStack removed number=%s remaining=%d", number, len(r.stack))
			return
		}
	}
}

// emitEvent hands evt to the sink unless the router has already failed.
func (r *router) emitEvent(evt Event) {
	r.mu.Lock()
	failed := r.err != nil
	r.mu.Unlock()
	if failed {
		return
	}
	r.deliver(evt)
}

// emitEventLocked is emitEvent for callers that hold r.mu.
func (r *router) emitEventLocked(evt Event) {
	if r.err != nil {
		return
	}
	r.deliver(evt)
}

func (r *router) deliver(evt Event) {
	trace.Printf("router", "event <- %s data=%s", evt.Name, trace.FormatControlLine(evt.Data))
	if r.sink != nil {
		r.sink(evt)
	}
}

func (r *router) failAll(err error) {
	r.mu.Lock()
	if r.err != nil {
		trace.Printf("router", "failAll already failed err=%v", r.err)
		r.mu.Unlock()
		return
	}
	if err == nil {
		err = ErrTransportClosed
	}
	r.err = err

	pending := r.pending
	r.pending = nil

	inflight := r.inflight
	r.inflight = make(map[string]*commandState)
	r.stack = nil

	trace.Printf("router", "failAll err=%v pending=%d inflight=%d", err, len(pending), len(inflight))
	r.mu.Unlock()

	for _, req := range pending {
		req.fail(err)
	}
	for _, state := range inflight {
		state.request.fail(err)
	}

	// closed before ready, so nothing that wakes on ready can find the router
	// still looking open.
	r.closedOnce.Do(func() { close(r.closed) })
	r.readyOnce.Do(func() { close(r.ready) })
}

// startWriter is lazy so a router that never sends commands needs no writer.
// one writer owns both pending registration and wire order; r.mu is never held
// across transport I/O. Close interrupts Send and joins this worker.
func (r *router) startWriter() {
	r.writerOnce.Do(func() {
		r.submissions = make(chan commandSubmission)
		r.writerDone = make(chan struct{})
		go r.writeLoop()
	})
}

func (r *router) writeLoop() {
	defer close(r.writerDone)
	for {
		select {
		case <-r.closed:
			return
		case submission := <-r.submissions:
			req := submission.request
			r.mu.Lock()
			err := r.err
			if err == nil {
				err = submission.ctx.Err()
			}
			if err != nil {
				r.mu.Unlock()
				req.fail(err)
				continue
			}
			// register before Send: a response may arrive before the write returns.
			r.pending = append(r.pending, req)
			r.mu.Unlock()
			if err := r.transport.Send(req.command); err != nil {
				// a failed write may have sent a partial command. continuing would make
				// response correlation unknowable, so terminate this connection.
				r.failAll(err)
				_ = r.transport.Close()
				return
			}
		}
	}
}

func (r *router) runCommand(cmd string) (commandResult, error) {
	return r.runCommandContext(context.Background(), cmd)
}

// submit queues cmd for the writer and returns the request to wait on.
func (r *router) submit(ctx context.Context, cmd string) (*commandRequest, error) {
	if cmd = strings.TrimSpace(cmd); cmd == "" {
		return nil, errEmptyCommand
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	trace.Printf("router", "dispatch -> %s", trace.FormatControlCommand(cmd))

	req := newCommandRequest(cmd)
	r.startWriter()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.closed:
		r.mu.Lock()
		err := r.err
		r.mu.Unlock()
		return nil, err
	case r.submissions <- commandSubmission{ctx: ctx, request: req}:
	}
	return req, nil
}

func (r *router) runCommandContext(ctx context.Context, cmd string) (commandResult, error) {
	req, err := r.submit(ctx, cmd)
	if err != nil {
		return commandResult{}, err
	}
	return req.waitContext(ctx)
}

// fireAndForget sends cmd without making the caller wait for its reply. The
// reply is still consumed, in the background, so response correlation stays
// intact; a failure is traced rather than returned.
func (r *router) fireAndForget(cmd string) {
	req, err := r.submit(context.Background(), cmd)
	if err != nil {
		trace.Printf("router", "fire-and-forget %s not sent: %v", trace.FormatControlCommand(cmd), err)
		return
	}
	go func() {
		if _, err := req.wait(); err != nil {
			trace.Printf("router", "fire-and-forget %s failed: %v", trace.FormatControlCommand(cmd), err)
		}
	}()
}

func (r *router) close() error {
	r.startWriter()
	r.failAll(ErrClosed)
	var err error
	if r.transport != nil {
		err = r.transport.Close()
	}
	<-r.writerDone
	return err
}

// parseFrame parses a control-mode guard line. tmux writes guards as the
// keyword plus exactly three integers (time, command number, flags) from one
// format string, so anything else is pane content rather than protocol.
func parseFrame(line, prefix string) (timeStr, number, flags string, err error) {
	if !isGuardLine(line, prefix) {
		return "", "", "", fmt.Errorf("unexpected prefix for %s: %q", prefix, line)
	}

	payload := strings.TrimPrefix(line, prefix)
	if !strings.HasPrefix(payload, " ") {
		return "", "", "", fmt.Errorf("malformed %s line: %q", prefix, line)
	}

	parts := strings.Split(payload[1:], " ")
	if len(parts) != 3 {
		return "", "", "", fmt.Errorf("malformed %s line: %q", prefix, line)
	}
	for _, part := range parts {
		if !isUnsignedDecimal(part) {
			return "", "", "", fmt.Errorf("malformed %s line: %q", prefix, line)
		}
	}

	return parts[0], parts[1], parts[2], nil
}

func isUnsignedDecimal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseEvent(line string) Event {
	raw := strings.TrimSpace(line)
	if strings.HasPrefix(raw, "%") {
		raw = raw[1:]
	}

	name := raw
	data := ""
	if idx := strings.IndexRune(raw, ' '); idx >= 0 {
		name = raw[:idx]
		data = strings.TrimSpace(raw[idx+1:])
	}

	fields := []string{}
	if data != "" {
		fields = strings.Fields(data)
	}

	return Event{
		Name:   name,
		Fields: fields,
		Data:   data,
		Raw:    line,
	}
}

func eventForError(name string, raw interface{}, err error) Event {
	return Event{
		Name:   name,
		Fields: []string{fmt.Sprint(raw)},
		Data:   fmt.Sprint(err),
		Raw:    fmt.Sprint(raw),
	}
}

// isClosed reports whether the router has stopped, either via close or
// because its transport ended.
func (r *router) isClosed() bool {
	select {
	case <-r.closed:
		return true
	default:
		return false
	}
}

// initialFailure returns the error the implicit attach-session block ended
// with, or nil if it succeeded or has not settled yet.
func (r *router) initialFailure() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.initialErr
}

// failure returns the error the router stopped with, or nil while running.
func (r *router) failure() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}
