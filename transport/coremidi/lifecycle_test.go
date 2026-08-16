package coremidi

import (
	"testing"

	"github.com/misofm/dave/transport"
)

func TestDriverLifecycleCloseWaitsForSendAndSynchronousCallback(t *testing.T) {
	lifecycle := newDriverLifecycle()
	if closed, installed := lifecycle.install(func(transport.Frame) {}); closed || !installed {
		t.Fatalf("install = closed:%t installed:%t", closed, installed)
	}
	if permission, prior := lifecycle.beginSend(); permission != sendAllowed || prior != 1 {
		t.Fatalf("beginSend() = %d, want allowed", permission)
	}
	if _, _, accepted := lifecycle.beginCallback(); !accepted {
		t.Fatal("synchronous callback was rejected while send was active")
	}

	// Closing marks the driver unavailable to new callbacks/queries before it
	// waits, but native teardown must remain blocked by both active paths.
	if permission := lifecycle.beginClose(); permission != closeOwner {
		t.Fatalf("beginClose() = %d, want owner", permission)
	}
	if permission, _ := lifecycle.beginSend(); permission != sendClosed {
		t.Fatalf("beginSend after close = %d, want closed", permission)
	}
	if _, _, accepted := lifecycle.beginCallback(); accepted {
		t.Fatal("callback was accepted after close began")
	}

	done := make(chan struct{})
	go func() {
		lifecycle.waitIdle()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("close lifecycle completed while send and callback were active")
	default:
	}

	lifecycle.finishSend()
	select {
	case <-done:
		t.Fatal("close lifecycle completed while callback was active")
	default:
	}
	lifecycle.finishCallback()
	<-done
}

func TestDriverLifecycleDetachWaitsForCallbackButNotSend(t *testing.T) {
	lifecycle := newDriverLifecycle()
	if _, installed := lifecycle.install(func(transport.Frame) {}); !installed {
		t.Fatal("install failed")
	}
	if permission, _ := lifecycle.beginSend(); permission != sendAllowed {
		t.Fatalf("beginSend() = %d, want allowed", permission)
	}
	if _, _, accepted := lifecycle.beginCallback(); !accepted {
		t.Fatal("callback was rejected")
	}

	done := make(chan struct{})
	go func() {
		if err := lifecycle.detachListener(); err != nil {
			t.Errorf("detachListener() error = %v", err)
		}
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("listener detach completed while callback was active")
	default:
	}
	lifecycle.finishCallback()
	<-done

	// A send already dispatched can finish after listener teardown, but a
	// response cannot call the detached listener.
	if _, _, accepted := lifecycle.beginCallback(); accepted {
		t.Fatal("callback was accepted after listener detach")
	}
	lifecycle.finishSend()
}

func TestDriverLifecycleExternalOperationsSerializeWithListenerDispatch(t *testing.T) {
	lifecycle := newDriverLifecycle()
	if _, installed := lifecycle.install(func(transport.Frame) {}); !installed {
		t.Fatal("install failed")
	}
	_, generation, accepted := lifecycle.beginCallback()
	if !accepted {
		t.Fatal("callback was rejected")
	}
	if _, dispatch := lifecycle.beginDispatch(generation); !dispatch {
		t.Fatal("dispatch was rejected")
	}
	if permission := lifecycle.queryPermission(); permission != sendAllowed {
		t.Fatalf("queryPermission() = %d, want allowed", permission)
	}
	if permission, prior := lifecycle.beginSend(); permission != sendAllowed || prior != 2 {
		t.Fatalf("beginSend() = %d, prior=%d; want allowed with prior 2", permission, prior)
	}
	lifecycle.finishSend()
	done := make(chan error, 1)
	go func() { done <- lifecycle.detachListener() }()
	select {
	case err := <-done:
		t.Fatalf("detach returned during active callback: %v", err)
	default:
	}
	lifecycle.finishDispatch()
	lifecycle.finishCallback()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDriverLifecyclePostSendBoundaryExcludesEarlierCallback(t *testing.T) {
	lifecycle := newDriverLifecycle()
	if closed, installed := lifecycle.install(func(transport.Frame) {}); closed || !installed {
		t.Fatal("listener was not installed")
	}
	permission, preparation := lifecycle.beginSend()
	if permission != sendAllowed || preparation != 1 {
		t.Fatalf("beginSend() = %d, %d", permission, preparation)
	}
	stale, _, accepted := lifecycle.beginCallback()
	if !accepted || stale != 2 {
		t.Fatalf("stale callback = %d, %t", stale, accepted)
	}
	boundary := lifecycle.reserveSendBoundary()
	if boundary != 3 || stale >= boundary {
		t.Fatalf("boundary = %d, stale = %d", boundary, stale)
	}
	eligible, _, accepted := lifecycle.beginCallback()
	if !accepted || eligible != 4 || eligible <= boundary {
		t.Fatalf("eligible callback = %d, %t", eligible, accepted)
	}
	lifecycle.finishCallback()
	lifecycle.finishCallback()
	lifecycle.finishSend()
}
