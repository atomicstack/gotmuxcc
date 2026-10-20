package gotmuxcc

import (
	"strings"
	"testing"
	"time"
)

// awaitSentCommand waits for the next command a fake transport saw and checks
// its prefix.
func awaitSentCommand(t *testing.T, sent <-chan string, prefix string) {
	t.Helper()
	select {
	case cmd := <-sent:
		if !strings.HasPrefix(cmd, prefix) {
			t.Fatalf("got command %q, want prefix %q", cmd, prefix)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for command")
	}
}

// newRouterWithInit builds a router that discards asynchronous events, for
// tests that only exercise command correlation.
func newRouterWithInit(t controlTransport, expectInitial bool) *router {
	return newRouterWithSink(t, expectInitial, nil)
}

// newEventRouter builds a router whose asynchronous events are collected on
// the returned channel, which holds plenty for any one test.
func newEventRouter(t controlTransport, expectInitial bool) (*router, <-chan Event) {
	events := make(chan Event, 64)
	sink := func(e Event) {
		select {
		case events <- e:
		default:
		}
	}
	return newRouterWithSink(t, expectInitial, sink), events
}

// aggregateError scripts tmux rejecting command with a one-line message.
func aggregateError(command string) scriptedResponse {
	return scriptedResponse{match: command, lines: []string{"%begin 1 1 1", "resource vanished", "%error 1 1 1"}}
}
