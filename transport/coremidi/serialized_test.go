package coremidi

import (
	"sync"
	"testing"
)

func TestSerializedSenderKeepsWholeFramesTogether(t *testing.T) {
	var sender serializedSender
	started := make(chan struct{})
	release := make(chan struct{})
	secondStarted := make(chan struct{})
	var mu sync.Mutex
	var order []string

	firstDone := make(chan struct{})
	go func() {
		sender.run(func() {
			mu.Lock()
			order = append(order, "first-chunk-1")
			mu.Unlock()
			close(started)
			<-release
			mu.Lock()
			order = append(order, "first-chunk-2")
			mu.Unlock()
		})
		close(firstDone)
	}()
	<-started
	secondDone := make(chan struct{})
	go func() {
		sender.run(func() {
			close(secondStarted)
			mu.Lock()
			order = append(order, "second-frame")
			mu.Unlock()
		})
		close(secondDone)
	}()
	select {
	case <-secondStarted:
		t.Fatal("second query entered while first logical frame was incomplete")
	default:
	}
	close(release)
	<-firstDone
	<-secondDone
	mu.Lock()
	defer mu.Unlock()
	if got, want := len(order), 3; got != want || order[0] != "first-chunk-1" || order[1] != "first-chunk-2" || order[2] != "second-frame" {
		t.Fatalf("send order = %v, want complete first frame before second", order)
	}
}
