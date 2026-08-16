package coremidi

import "testing"

func TestOrderedIngressDoesNotDispatchLaterCallbackFirst(t *testing.T) {
	ingress := newOrderedIngress()
	secondStarted := make(chan struct{})
	secondDone := make(chan struct{})
	go func() {
		close(secondStarted)
		ingress.enter(2)
		ingress.leave()
		close(secondDone)
	}()
	<-secondStarted

	ingress.enter(1)
	select {
	case <-secondDone:
		t.Fatal("second callback entered before first callback released ingress")
	default:
	}
	ingress.leave()
	<-secondDone
}

func TestQueryBarrierWaitsForEarlierCallbackTicket(t *testing.T) {
	ingress := newOrderedIngress()
	barrierEntered := make(chan struct{})
	go func() {
		ingress.enter(2)
		close(barrierEntered)
		ingress.leave()
	}()
	ingress.enter(1)
	select {
	case <-barrierEntered:
		t.Fatal("query barrier passed an earlier callback ticket")
	default:
	}
	ingress.leave()
	<-barrierEntered
}
