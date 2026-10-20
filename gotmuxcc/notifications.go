package gotmuxcc

import (
	"context"
	"sync"
)

// DefaultNotificationBuffer is how many notifications a subscriber returned by
// Notifications retains while it is not reading. See WithNotificationBuffer.
const DefaultNotificationBuffer = 64

// WithNotificationBuffer sets how many notifications each subscriber returned
// by Notifications retains while it is not reading. Beyond that, notifications
// are dropped and counted, and the count is delivered as an
// OverflowNotification in sequence once the subscriber reads again. Values
// below 1 select DefaultNotificationBuffer.
func WithNotificationBuffer(n int) ConstructorOption {
	return func(cfg *constructorConfig) {
		if n > 0 {
			cfg.notificationBuffer = n
		}
	}
}

// OverflowNotification reports that Dropped notifications were discarded
// because the subscriber was not reading and its buffer was full. It is
// delivered in sequence: after the last retained notification and before the
// first one that arrived once there was room again. Treat it as "state
// unknown" and refetch whatever the stream was keeping current.
type OverflowNotification struct {
	Dropped int
}

func (OverflowNotification) notificationType() string { return "overflow" }

// UnknownNotification carries a control-mode line the library did not
// recognise: a notification tmux added after this version was written, or one
// of the router's own diagnostics such as an output line outside any command
// block. Event holds the parsed line.
type UnknownNotification struct {
	Event Event
}

func (UnknownNotification) notificationType() string { return "unknown" }

// ReconnectedNotification is delivered to every subscriber when the client
// opens a control connection while the stream exists: after tmux exited and
// the client redialed, or when a client constructed with no server connects
// for the first time. Everything the stream was keeping current may have
// changed in between, so refetch it. Notifications tmux sends on attach, such
// as %session-changed, may arrive just before or just after it. Subscriptions
// made with Subscribe live on the tmux client and do not survive the
// reconnect; re-apply them on receipt.
type ReconnectedNotification struct{}

func (ReconnectedNotification) notificationType() string { return "reconnected" }

// DisconnectedNotification is delivered when the client's control connection
// ends. Err says why: ErrTransportClosed, an *ExitError after %exit, or the
// transport's own failure. While a subscriber exists the client redials on
// its own, with backoff, and announces success with ReconnectedNotification.
type DisconnectedNotification struct {
	Err error
}

func (DisconnectedNotification) notificationType() string { return "disconnected" }

// Notifications returns a stream of the control-mode notifications tmux sends
// on this client's connection, for the lifetime of the client. Each call
// creates an independent subscriber with its own buffer (see
// WithNotificationBuffer); the channel is closed by Close, and a call on a nil
// or closed client returns a channel that is already closed. Lines the
// library does not recognise arrive as UnknownNotification.
//
// The stream outlives any one connection. When tmux exits, subscribers receive
// a DisconnectedNotification and the client redials on its own, with backoff,
// for as long as a subscriber exists — a client nobody listens to keeps
// reconnecting lazily, on its next command. Once a connection is open again a
// ReconnectedNotification is delivered and notifications continue on the same
// channel. Subscribing while the client has no connection starts the redialing.
//
// Which notifications tmux sends depends on the session the control client is
// attached to (control-notify.c): %layout-change is sent only for windows in
// that session, and %window-add, %window-close and %window-renamed arrive as
// their %unlinked-window-* counterparts for windows in other sessions.
// %sessions-changed, %session-renamed, %session-window-changed,
// %window-pane-changed, %pane-mode-changed, %client-* and %paste-buffer-* are
// server-wide. A pane split, killed or resized in another session therefore
// produces no notification on this connection; see SubscribeServerTopology.
func (t *Tmux) Notifications() <-chan Notification {
	return t.NotificationsContext(context.Background())
}

// NotificationsContext is Notifications with a lifetime: the channel is also
// closed, and the subscription dropped, once ctx is done.
func (t *Tmux) NotificationsContext(ctx context.Context) <-chan Notification {
	if t == nil || t.hub == nil {
		return closedNotifications()
	}
	sub := t.hub.subscribe()
	if t.disconnected() {
		t.startRedial()
	}
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				sub.unsubscribe()
			case <-sub.stop:
			}
		}()
	}
	return sub.out
}

func closedNotifications() <-chan Notification {
	ch := make(chan Notification)
	close(ch)
	return ch
}

// eventSink is where routers deliver asynchronous events: the notification
// hub, when the client has one.
func (t *Tmux) eventSink() func(Event) {
	if t.hub == nil {
		return nil
	}
	return t.hub.publishEvent
}

// notificationHub fans events out to subscribers. It belongs to the Tmux, not
// to a router, so a stream survives the router being replaced on reconnect.
type notificationHub struct {
	size int

	mu     sync.Mutex
	subs   map[*notificationSubscriber]struct{}
	closed bool
}

func newNotificationHub(size int) *notificationHub {
	if size < 1 {
		size = DefaultNotificationBuffer
	}
	return &notificationHub{size: size, subs: make(map[*notificationSubscriber]struct{})}
}

func (h *notificationHub) subscribe() *notificationSubscriber {
	s := &notificationSubscriber{
		hub:  h,
		size: h.size,
		out:  make(chan Notification),
		wake: make(chan struct{}, 1),
		stop: make(chan struct{}),
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		s.stopPump()
		close(s.out)
		return s
	}
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	go s.pump()
	return s
}

func (h *notificationHub) remove(s *notificationSubscriber) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
}

func (h *notificationHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// publishEvent types the event and offers it to every subscriber. It never
// blocks: a subscriber that is not reading has the notification queued or,
// past its buffer, counted.
func (h *notificationHub) publishEvent(e Event) {
	n := e.Notification()
	if n == nil {
		n = &UnknownNotification{Event: e}
	}
	h.publish(n)
}

func (h *notificationHub) publish(n Notification) {
	h.mu.Lock()
	subs := make([]*notificationSubscriber, 0, len(h.subs))
	for s := range h.subs {
		subs = append(subs, s)
	}
	h.mu.Unlock()
	for _, s := range subs {
		s.offer(n)
	}
}

// close ends every subscription; later subscribe calls return a closed stream.
func (h *notificationHub) close() {
	h.mu.Lock()
	h.closed = true
	subs := h.subs
	h.subs = make(map[*notificationSubscriber]struct{})
	h.mu.Unlock()
	for s := range subs {
		s.stopPump()
	}
}

// notificationSubscriber is one Notifications stream: a bounded queue filled
// by the hub and drained into out by pump.
type notificationSubscriber struct {
	hub  *notificationHub
	size int
	out  chan Notification

	mu    sync.Mutex
	queue []Notification
	// items counts the entries of queue that are notifications rather than
	// the overflow marker; marker is that entry while drops are being
	// counted. It is always the queue's tail, since nothing is appended while
	// it exists.
	items  int
	marker *OverflowNotification

	wake     chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
}

// offer queues n, or counts it as dropped when the buffer is full.
func (s *notificationSubscriber) offer(n Notification) {
	s.mu.Lock()
	switch {
	case s.marker != nil:
		s.marker.Dropped++
	case s.items >= s.size:
		s.marker = &OverflowNotification{Dropped: 1}
		s.queue = append(s.queue, s.marker)
	default:
		s.queue = append(s.queue, n)
		s.items++
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// pump delivers the queue to out in order. A notification stays queued, and
// counted against the buffer, until it has been received, so the buffer holds
// exactly size notifications for a consumer that is not reading.
func (s *notificationSubscriber) pump() {
	defer close(s.out)
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			s.mu.Unlock()
			select {
			case <-s.wake:
				continue
			case <-s.stop:
				return
			}
		}
		head := s.queue[0]
		if marker, ok := head.(*OverflowNotification); ok {
			// Detach the marker so drops from here on start a new one; its
			// count is final once detached, so a copy is safe to hand out.
			s.queue = s.queue[1:]
			s.marker = nil
			s.mu.Unlock()
			select {
			case s.out <- &OverflowNotification{Dropped: marker.Dropped}:
			case <-s.stop:
				return
			}
			continue
		}
		s.mu.Unlock()
		select {
		case s.out <- head:
		case <-s.stop:
			return
		}
		s.mu.Lock()
		s.queue = s.queue[1:]
		s.items--
		s.mu.Unlock()
	}
}

func (s *notificationSubscriber) stopPump() {
	s.stopOnce.Do(func() { close(s.stop) })
}

func (s *notificationSubscriber) unsubscribe() {
	s.hub.remove(s)
	s.stopPump()
}
