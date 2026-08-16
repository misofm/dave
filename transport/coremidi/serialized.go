package coremidi

import "sync"

// serializedSender keeps one complete logical query together. CoreMIDI may
// split a long SysEx frame into several native packets, so per-packet locking
// would allow another query to corrupt its byte stream between chunks.
type serializedSender struct{ mu sync.Mutex }

func (s *serializedSender) run(send func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	send()
}
