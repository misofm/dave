// Package transport defines the deliberately small I/O seam used by Dave's
// read-only probes. It has no generic send, write, restore, or persistent
// mutation operation.
package transport

import (
	"context"
	"errors"
	"fmt"
)

const (
	MaxEndpointBytes = 256
	MaxFrameBytes    = 64 << 10
	MaxQueryIDBytes  = 256
	MaxCompoundSteps = 8
)

// Endpoint is a transport-local, adapter-defined receive/send address, such
// as a selected USB MIDI port. It is intentionally opaque to callers.
type Endpoint string

// Frame is one inbound transport message supplied to a listener. Adapters may
// reuse its backing storage; consumers must copy Data before retaining it.
type Frame struct {
	Endpoint Endpoint
	Data     []byte
	// Sequence is a transport-assigned, monotonically increasing callback
	// sequence for this endpoint. Messages parsed from one native callback may
	// share a sequence. Read-only query evidence requires a nonzero value.
	Sequence uint64
}

// QueryReceipt establishes a conservative transport-local causal boundary.
// The CoreMIDI implementation publishes this boundary only after the native
// send returns, so a response is eligible only when its Frame.Sequence is
// greater than PriorInboundSequence. This excludes every pre-send callback,
// but may also exclude a synchronous or ultra-early response observed during
// the native send.
type QueryReceipt struct {
	PriorInboundSequence uint64
}

// ResponseMatcher is supplied by an adapter when it registers a query. It
// must return nil only for a response that establishes the query's evidence.
// The runner supplies an independent copy of the received frame.
type ResponseMatcher func(Frame) error

// ResponseCollector consumes candidate frames for one execution of a query.
// Unrelated frames return accepted=false without an error. A relevant but
// malformed or inconsistent frame returns an error. Complete may be true only
// when accepted is also true. Implementations must bound all retained state.
type ResponseCollector interface {
	Consume(Frame) (accepted, complete bool, err error)
}

// ResponseCollectorFactory creates fresh response state for every query
// execution. Query values never retain mutable collection state, so one fixed
// registry can be reused safely across sessions.
type ResponseCollectorFactory func() ResponseCollector

// QueryValidator is implemented by a device adapter that recognizes a
// read-only request frame. It is an explicit trusted-code boundary: Dave
// prevents untrusted northbound request data from bypassing this validator,
// but Go code that constructs an adapter is trusted to implement it honestly.
type QueryValidator interface {
	ValidateReadOnlyQuery(endpoint Endpoint, data []byte) error
}

// Query is an immutable adapter-validated read request. Its fields are
// private so northbound callers cannot synthesize arbitrary raw send frames.
type Query struct {
	id               string
	endpoint         Endpoint
	data             []byte
	match            ResponseMatcher
	collectorFactory ResponseCollectorFactory
	validated        bool
}

// NewAdapterValidatedQuery registers one adapter-owned query and its required
// response matcher. It first asks the concrete adapter to validate the bytes,
// then copies them and records that validation. This is a northbound safety
// boundary, not a sandbox against arbitrary trusted Go code.
func NewAdapterValidatedQuery(validator QueryValidator, id string, endpoint Endpoint, data []byte, match ResponseMatcher) (Query, error) {
	if id == "" || len(id) > MaxQueryIDBytes {
		return Query{}, fmt.Errorf("query id is required and may not exceed %d bytes", MaxQueryIDBytes)
	}
	if endpoint == "" || len(endpoint) > MaxEndpointBytes {
		return Query{}, fmt.Errorf("query endpoint is required and may not exceed %d bytes", MaxEndpointBytes)
	}
	if len(data) == 0 || len(data) > MaxFrameBytes {
		return Query{}, fmt.Errorf("query data must contain 1..%d bytes", MaxFrameBytes)
	}
	if match == nil {
		return Query{}, errors.New("query response matcher is required")
	}
	if validator == nil {
		return Query{}, errors.New("adapter query validator is required")
	}
	if err := validator.ValidateReadOnlyQuery(endpoint, append([]byte(nil), data...)); err != nil {
		return Query{}, fmt.Errorf("adapter rejected read-only query %q: %w", id, err)
	}
	factory := func() ResponseCollector { return &singleFrameCollector{match: match} }
	return Query{id: id, endpoint: endpoint, data: append([]byte(nil), data...), match: match, collectorFactory: factory, validated: true}, nil
}

// NewAdapterValidatedCollectingQuery registers a read request whose response
// may span multiple frames. The factory is exercised once during construction
// and again for each execution; it must always return independent, non-nil,
// bounded state.
func NewAdapterValidatedCollectingQuery(validator QueryValidator, id string, endpoint Endpoint, data []byte, factory ResponseCollectorFactory) (Query, error) {
	if factory == nil {
		return Query{}, errors.New("query response collector factory is required")
	}
	collector := factory()
	if collector == nil {
		return Query{}, errors.New("query response collector factory returned nil")
	}
	query, err := NewAdapterValidatedQuery(validator, id, endpoint, data, func(frame Frame) error {
		fresh := factory()
		if fresh == nil {
			return errors.New("query response collector factory returned nil")
		}
		accepted, complete, err := fresh.Consume(frame)
		if err != nil {
			return err
		}
		if !accepted || !complete {
			return errors.New("response does not complete query in one frame")
		}
		return nil
	})
	if err != nil {
		return Query{}, err
	}
	query.collectorFactory = factory
	return query, nil
}

func (q Query) ID() string { return q.id }

func (q Query) Endpoint() Endpoint { return q.endpoint }

// Bytes returns an independent copy only for a trusted transport adapter to
// issue this pre-registered query. Higher northbound layers receive query IDs,
// not Query values, and have no generic raw send API.
func (q Query) Bytes() []byte { return append([]byte(nil), q.data...) }

// AdapterValidated reports whether the query was created through
// NewAdapterValidatedQuery. It is primarily used by the runner to reject zero
// values or registry entries that did not cross the adapter-validation seam.
func (q Query) AdapterValidated() bool { return q.validated }

// NewResponseCollector returns fresh bounded matcher state for one execution.
func (q Query) NewResponseCollector() (ResponseCollector, error) {
	if !q.validated || q.collectorFactory == nil {
		return nil, errors.New("query is not adapter-validated")
	}
	collector := q.collectorFactory()
	if collector == nil {
		return nil, errors.New("query response collector factory returned nil")
	}
	return collector, nil
}

// Match evaluates a candidate response using independently copied frame data.
func (q Query) Match(frame Frame) error {
	if q.match == nil {
		return errors.New("query is not adapter-validated")
	}
	if frame.Endpoint != q.endpoint {
		return fmt.Errorf("response endpoint %q does not match query endpoint %q", frame.Endpoint, q.endpoint)
	}
	if len(frame.Data) == 0 || len(frame.Data) > MaxFrameBytes {
		return fmt.Errorf("response frame must contain 1..%d bytes", MaxFrameBytes)
	}
	cloned := Frame{Endpoint: frame.Endpoint, Data: append([]byte(nil), frame.Data...), Sequence: frame.Sequence}
	return q.match(cloned)
}

type singleFrameCollector struct {
	match ResponseMatcher
}

func (c *singleFrameCollector) Consume(frame Frame) (bool, bool, error) {
	if c == nil || c.match == nil {
		return false, false, errors.New("query response matcher is required")
	}
	if err := c.match(Frame{Endpoint: frame.Endpoint, Data: append([]byte(nil), frame.Data...), Sequence: frame.Sequence}); err != nil {
		return false, false, nil
	}
	return true, true, nil
}

// CompoundQuery is an immutable logical read made exclusively from two or
// more adapter-validated Query values on one endpoint. It has no raw byte
// constructor and does not widen the transport's send authority.
type CompoundQuery struct {
	id        string
	endpoint  Endpoint
	steps     []Query
	validated bool
}

func NewCompoundQuery(id string, steps ...Query) (CompoundQuery, error) {
	if id == "" || len(id) > MaxQueryIDBytes {
		return CompoundQuery{}, fmt.Errorf("compound query id is required and may not exceed %d bytes", MaxQueryIDBytes)
	}
	if len(steps) < 2 || len(steps) > MaxCompoundSteps {
		return CompoundQuery{}, fmt.Errorf("compound query must contain 2..%d steps", MaxCompoundSteps)
	}
	endpoint := steps[0].Endpoint()
	seen := make(map[string]struct{}, len(steps))
	cloned := make([]Query, len(steps))
	for index, step := range steps {
		if !step.AdapterValidated() || step.ID() == "" {
			return CompoundQuery{}, fmt.Errorf("compound query step %d is not adapter-validated", index)
		}
		if step.Endpoint() != endpoint {
			return CompoundQuery{}, fmt.Errorf("compound query step %q uses endpoint %q instead of %q", step.ID(), step.Endpoint(), endpoint)
		}
		if _, duplicate := seen[step.ID()]; duplicate {
			return CompoundQuery{}, fmt.Errorf("compound query repeats step id %q", step.ID())
		}
		seen[step.ID()] = struct{}{}
		cloned[index] = step
	}
	return CompoundQuery{id: id, endpoint: endpoint, steps: cloned, validated: true}, nil
}

func (q CompoundQuery) ID() string { return q.id }

func (q CompoundQuery) Endpoint() Endpoint { return q.endpoint }

func (q CompoundQuery) AdapterValidated() bool { return q.validated }

// Steps returns an independent slice of immutable Query values.
func (q CompoundQuery) Steps() []Query { return append([]Query(nil), q.steps...) }

// Listener receives inbound frames for one endpoint. Implementations must
// return quickly: the probe's listener copies and queues each frame.
type Listener func(Frame)

// Subscription detaches a listener. Close must be safe to call once after a
// successful Listen, including when a probe exits through cancellation. Once
// Close returns nil, the adapter must not invoke that listener again. Callers
// must not synchronously call Close from the listener itself: adapters may
// wait for the active callback, or return a documented retryable error, to
// avoid self-deadlock. Schedule teardown after the listener returns.
type Subscription interface {
	Close() error
}

// ReadOnly is the complete physical-driver seam exposed to probes. Query is
// intentionally narrower than raw Send: it accepts only an immutable,
// pre-registered Query. No write or persistent operation is available here.
//
// Listen must return after installing the callback. Query must initiate the
// request, publish a documented conservative receipt, and return promptly; it
// must not wait for the response. A receipt may be stricter than the physical
// send instant, but it must never permit a callback that began before the
// request. Both methods must honor ctx. Callers must not invoke Query from a
// listener callback:
// synchronous transports may wait for that callback before initiating another
// request. Those rules make the probe's injected per-query deadline meaningful
// without spawning an uncancellable send goroutine that could emit a late
// hardware message after a session has already failed.
type ReadOnly interface {
	Listen(ctx context.Context, endpoint Endpoint, listener Listener) (Subscription, error)
	Query(ctx context.Context, query Query) (QueryReceipt, error)
}
