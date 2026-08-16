package coremidi

import (
	"sync"

	"github.com/misofm/dave/transport"
)

// driverLifecycle keeps native-port disposal separate from prompt CoreMIDI
// sends. In particular, MIDISend can synchronously re-enter the input
// callback for a virtual destination, so callers must never hold this lock
// while crossing into CoreMIDI.
type driverLifecycle struct {
	mu        sync.Mutex
	condition *sync.Cond

	listener    transport.Listener
	closed      bool
	sends       int
	callbacks   int
	generation  uint64
	nextIngress uint64
}

func newDriverLifecycle() *driverLifecycle {
	lifecycle := &driverLifecycle{}
	lifecycle.condition = sync.NewCond(&lifecycle.mu)
	return lifecycle
}

func (l *driverLifecycle) install(listener transport.Listener) (closed, installed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return true, false
	}
	if l.listener != nil {
		return false, false
	}
	l.listener = listener
	l.generation++
	return false, true
}

type sendPermission uint8

const (
	sendAllowed sendPermission = iota
	sendClosed
	sendWithoutListener
)

func (l *driverLifecycle) queryPermission() sendPermission {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return sendClosed
	}
	if l.listener == nil {
		return sendWithoutListener
	}
	return sendAllowed
}

func (l *driverLifecycle) beginSend() (sendPermission, uint64) {
	if permission := l.queryPermission(); permission != sendAllowed {
		return permission, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// Query may have waited for send serialization after the first check.
	if l.closed {
		return sendClosed, 0
	}
	if l.listener == nil {
		return sendWithoutListener, 0
	}
	l.sends++
	// Reserve a ticket in the same ordered stream as native callbacks. Query
	// uses it to wait for every earlier callback and reset partial parser state
	// before crossing the physical send boundary.
	l.nextIngress++
	return sendAllowed, l.nextIngress
}

// reserveSendBoundary creates a conservative post-MIDISend ingress barrier.
// Every callback that began before this ticket is ineligible as evidence for
// the query. This deliberately also excludes a response delivered
// synchronously from MIDISend: losing an exceptionally early response and
// timing out is safer than accepting a stale callback that began in the gap
// before the native send.
func (l *driverLifecycle) reserveSendBoundary() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nextIngress++
	return l.nextIngress
}

func (l *driverLifecycle) finishSend() {
	l.mu.Lock()
	l.sends--
	if l.sends == 0 {
		l.condition.Broadcast()
	}
	l.mu.Unlock()
}

func (l *driverLifecycle) beginCallback() (sequence, generation uint64, accepted bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.listener == nil {
		return 0, 0, false
	}
	l.callbacks++
	l.nextIngress++
	return l.nextIngress, l.generation, true
}

func (l *driverLifecycle) finishCallback() {
	l.mu.Lock()
	l.callbacks--
	if l.callbacks == 0 {
		l.condition.Broadcast()
	}
	l.mu.Unlock()
}

func (l *driverLifecycle) beginDispatch(generation uint64) (transport.Listener, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.listener == nil || l.generation != generation {
		return nil, false
	}
	return l.listener, true
}

func (l *driverLifecycle) finishDispatch() {}

func (l *driverLifecycle) detachListener() error {
	l.mu.Lock()
	l.listener = nil
	l.generation++
	for l.callbacks > 0 {
		l.condition.Wait()
	}
	l.mu.Unlock()
	return nil
}

// beginClose prevents new sends and callbacks. It reports whether this caller
// owns native teardown; later Close calls observe the already-closed state.
type closePermission uint8

const (
	closeOwner closePermission = iota
	closeAlready
)

func (l *driverLifecycle) beginClose() closePermission {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return closeAlready
	}
	l.closed = true
	l.listener = nil
	l.generation++
	return closeOwner
}

func (l *driverLifecycle) waitIdle() {
	l.mu.Lock()
	for l.sends > 0 || l.callbacks > 0 {
		l.condition.Wait()
	}
	l.mu.Unlock()
}
