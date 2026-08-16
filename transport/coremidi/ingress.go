package coremidi

import "sync"

// orderedIngress serializes the complete native callback path. Tickets are
// assigned while the callback lifecycle lock is held, so packet copying,
// MIDI-stream parsing, and listener dispatch occur in that same arrival
// order even when CoreMIDI invokes read callbacks concurrently.
type orderedIngress struct {
	mu        sync.Mutex
	condition *sync.Cond
	next      uint64
}

func newOrderedIngress() *orderedIngress {
	ingress := &orderedIngress{next: 1}
	ingress.condition = sync.NewCond(&ingress.mu)
	return ingress
}

// enter waits for sequence to become the next callback, then leaves the
// ingress lock held. Call leave exactly once after all packet reads, parsing,
// and listener dispatch have completed.
func (i *orderedIngress) enter(sequence uint64) {
	i.mu.Lock()
	for sequence != i.next {
		i.condition.Wait()
	}
}

func (i *orderedIngress) leave() {
	i.next++
	i.condition.Broadcast()
	i.mu.Unlock()
}
