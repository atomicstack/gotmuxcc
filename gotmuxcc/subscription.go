package gotmuxcc

import (
	"context"
	"fmt"
	"strings"
)

// SubscriptionTarget specifies what a subscription monitors.
type SubscriptionTarget string

const (
	// SubSession monitors the session level (no specific pane or window).
	SubSession SubscriptionTarget = ""
	// SubAllPanes monitors all panes in the attached session.
	SubAllPanes SubscriptionTarget = "%*"
	// SubAllWindows monitors all windows in the attached session.
	SubAllWindows SubscriptionTarget = "@*"
)

// SubPane returns a subscription target for a specific pane (e.g. "%0").
func SubPane(paneID string) SubscriptionTarget {
	return SubscriptionTarget(paneID)
}

// SubWindow returns a subscription target for a specific window (e.g. "@0").
func SubWindow(windowID string) SubscriptionTarget {
	return SubscriptionTarget(windowID)
}

// ServerTopologyFormat is the format SubscribeServerTopology registers. Its
// loops run over every session on the server, each session's windows and each
// window's panes, so the value changes whenever a session, window or pane is
// created, destroyed, linked, unlinked or moved anywhere on the server:
//
//	$0[@0:0(%0/%1/)@2:1(%3/)]$1[@1:0(%2/)]
//
// Callers wanting more (window names, layouts, pane titles) can register
// their own format with Subscribe and SubSession; the #{S:...} loop is what
// lets a subscription scoped to the attached session see the whole server.
const ServerTopologyFormat = "#{S:#{session_id}[#{W:#{window_id}:#{window_index}(#{P:#{pane_id}/})}]}"

// Subscribe registers a control-mode subscription: tmux evaluates format once
// a second (monitor.c) and sends a %subscription-changed notification —
// delivered through Notifications as a SubscriptionChangedNotification — each
// time the value differs from the last one it sent.
//
// Every target is scoped to the session the control client is attached to.
// SubAllPanes and SubAllWindows cover that session's panes and windows, a
// pane or window id is reported only while it is linked into that session,
// and SubSession evaluates against it. The format itself may look further
// afield, which is how SubscribeServerTopology sees the whole server.
//
// Subscriptions live on the tmux client and are lost when the connection
// ends; re-apply them on ReconnectedNotification. The name must not contain a
// colon.
func (t *Tmux) Subscribe(name string, target SubscriptionTarget, format string) error {
	return t.SubscribeContext(context.Background(), name, target, format)
}

// SubscribeContext is Subscribe with cancellation.
func (t *Tmux) SubscribeContext(ctx context.Context, name string, target SubscriptionTarget, format string) error {
	if strings.Contains(name, ":") {
		return fmt.Errorf("subscription name must not contain colons: %q", name)
	}
	arg := fmt.Sprintf("%s:%s:%s", name, string(target), format)
	_, err := t.runCommandContext(ctx, fmt.Sprintf("refresh-client -B %s", quoteArgument(arg)))
	if err != nil {
		return fmt.Errorf("failed to subscribe %q: %w", name, err)
	}
	return nil
}

// Unsubscribe removes a previously registered subscription by name.
func (t *Tmux) Unsubscribe(name string) error {
	return t.UnsubscribeContext(context.Background(), name)
}

// UnsubscribeContext is Unsubscribe with cancellation.
func (t *Tmux) UnsubscribeContext(ctx context.Context, name string) error {
	_, err := t.runCommandContext(ctx, fmt.Sprintf("refresh-client -B %s", quoteArgument(name)))
	if err != nil {
		return fmt.Errorf("failed to unsubscribe %q: %w", name, err)
	}
	return nil
}

// SubscribeServerTopology registers a session-level subscription to
// ServerTopologyFormat under name. Its SubscriptionChangedNotification is the
// one signal a single control connection gets for topology changes in
// sessions other than the one it is attached to: %layout-change and the
// per-pane subscriptions only cover the attached session. Changes are reported
// at most once a second; treat the notification as "refetch".
func (t *Tmux) SubscribeServerTopology(name string) error {
	return t.SubscribeServerTopologyContext(context.Background(), name)
}

// SubscribeServerTopologyContext is SubscribeServerTopology with cancellation.
func (t *Tmux) SubscribeServerTopologyContext(ctx context.Context, name string) error {
	return t.SubscribeContext(ctx, name, SubSession, ServerTopologyFormat)
}
