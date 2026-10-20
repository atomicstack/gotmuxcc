package gotmuxcc

import "time"

const (
	redialInitialBackoff = 100 * time.Millisecond
	redialMaxBackoff     = 2 * time.Second
)

// connected runs once a router has been installed: it watches for the
// connection ending and tells any subscribers about the new connection.
func (t *Tmux) connected(r *router) {
	go t.watchRouter(r)
	if t.hub != nil && t.hub.count() > 0 {
		t.hub.publish(&ReconnectedNotification{})
	}
}

// watchRouter waits for r to stop and, if anyone is listening, reports the
// loss and starts redialing. Nothing is reported when the client itself is
// closing.
func (t *Tmux) watchRouter(r *router) {
	<-r.closed
	if t.isClosed() || t.hub == nil || t.hub.count() == 0 {
		return
	}
	t.hub.publish(&DisconnectedNotification{Err: r.failure()})
	t.startRedial()
}

// disconnected reports whether no connection is live or being opened.
func (t *Tmux) disconnected() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.connecting == nil && (t.router == nil || t.router.isClosed())
}

// startRedial begins redialing in the background unless the client is closed
// or its context is done, nobody is subscribed, or a loop is already running.
func (t *Tmux) startRedial() {
	if t.hub == nil || t.hub.count() == 0 || t.dial.ctx.Err() != nil {
		return
	}
	t.mu.Lock()
	if t.closed || t.redialing {
		t.mu.Unlock()
		return
	}
	t.redialing = true
	t.mu.Unlock()
	go t.redialLoop()
}

// redialLoop reconnects with exponential backoff while a subscriber exists.
// Each attempt is one `tmux -C -N` that starts nothing, so attempts against an
// empty socket are cheap. The loop stops when the client closes or the last
// subscriber leaves, and re-checks after clearing its flag so a loss or a
// subscription that raced its exit is picked up by a fresh loop.
func (t *Tmux) redialLoop() {
	defer func() {
		t.mu.Lock()
		t.redialing = false
		t.mu.Unlock()
		if t.disconnected() {
			t.startRedial()
		}
	}()

	backoff := redialInitialBackoff
	for {
		if t.isClosed() || t.hub.count() == 0 {
			return
		}
		if _, err := t.liveRouter(t.dial.ctx); err == nil {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-t.done:
			timer.Stop()
			return
		case <-t.dial.ctx.Done():
			timer.Stop()
			return
		}
		if backoff *= 2; backoff > redialMaxBackoff {
			backoff = redialMaxBackoff
		}
	}
}
