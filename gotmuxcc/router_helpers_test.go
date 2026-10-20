package gotmuxcc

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
