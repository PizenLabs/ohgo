package tui

// drainPublishedEvents reads events already queued by a finished test turn or
// synchronous command. Production publication is non-blocking into a buffered
// channel, so once the producer has returned every event is queued; a
// non-blocking drain avoids a fixed multi-second settle timeout in tests.
func drainPublishedEvents(p *Program) []Event {
	var events []Event
	for {
		select {
		case event := <-p.events:
			events = append(events, event)
		default:
			return events
		}
	}
}
