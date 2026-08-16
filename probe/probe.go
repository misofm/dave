// Package probe runs bounded, transport-neutral, read-only evidence sessions.
// It has no physical driver and cannot issue arbitrary raw or mutating frames.
package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/misofm/dave/trace"
	"github.com/misofm/dave/transport"
)

var traceTransportPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

const (
	MaxEndpoints     = 32
	MaxQueries       = 128
	MaxFrames        = 32768
	MaxQueueCapacity = 1024
	MaxTimeout       = 30 * time.Second
	DefaultTimeout   = time.Second
	DefaultMaxFrames = 256
	DefaultQueueSize = 64
)

// Clock is injected so timeout behavior can be deterministic in tests. It
// intentionally uses a stoppable timer so completed probes do not retain a
// live deadline.
type Clock interface {
	Now() time.Time
	NewTimer(time.Duration) Timer
}

type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) NewTimer(duration time.Duration) Timer {
	return systemTimer{Timer: time.NewTimer(duration)}
}

type systemTimer struct{ *time.Timer }

func (timer systemTimer) C() <-chan time.Time { return timer.Timer.C }

// Config establishes all allowed endpoints and adapter-validated queries
// before a northbound caller can start a session.
type Config struct {
	// TraceTransport is the replayable transport kind written to raw-frame
	// records (for example "usb-midi"). Endpoint identity is retained in trace
	// metadata, never substituted for the transport kind.
	TraceTransport  string
	Endpoints       []transport.Endpoint
	Queries         []transport.Query
	CompoundQueries []transport.CompoundQuery
	DefaultTimeout  time.Duration
	MaxTimeout      time.Duration
	MaxFrames       int
	QueueCapacity   int
	Clock           Clock
}

// Request has no raw frame field. Callers can select passive endpoints and
// pre-registered query IDs only.
type Request struct {
	Observe []transport.Endpoint
	Queries []string
	Timeout time.Duration
}

type Capability string

const (
	PassiveObservation Capability = "passive-observation"
	RegisteredQuery    Capability = "registered-query"
)

// Runner owns a fixed read-only transport and a fully validated registry.
type Runner struct {
	transport transport.ReadOnly
	clock     Clock
	config    Config
	endpoints map[transport.Endpoint]struct{}
	queries   map[string]registeredRead
	running   chan struct{}
}

// New validates and freezes the probe registry. Query bytes and matcher state
// are owned by transport.Query; the runner never accepts a caller-supplied raw
// outbound frame.
func New(readOnly transport.ReadOnly, config Config) (*Runner, error) {
	if readOnly == nil {
		return nil, errors.New("read-only transport is required")
	}
	if err := normalizeConfig(&config); err != nil {
		return nil, err
	}
	endpoints := make(map[transport.Endpoint]struct{}, len(config.Endpoints))
	for _, endpoint := range config.Endpoints {
		if endpoint == "" || len(endpoint) > transport.MaxEndpointBytes {
			return nil, fmt.Errorf("invalid endpoint %q", endpoint)
		}
		if _, exists := endpoints[endpoint]; exists {
			return nil, fmt.Errorf("duplicate endpoint %q", endpoint)
		}
		endpoints[endpoint] = struct{}{}
	}
	queries := make(map[string]registeredRead, len(config.Queries)+len(config.CompoundQueries))
	for _, query := range config.Queries {
		if !query.AdapterValidated() || query.ID() == "" || len(query.ID()) > transport.MaxQueryIDBytes {
			return nil, errors.New("registered query is not adapter-validated")
		}
		if _, exists := endpoints[query.Endpoint()]; !exists {
			return nil, fmt.Errorf("query %q references unregistered endpoint %q", query.ID(), query.Endpoint())
		}
		if _, exists := queries[query.ID()]; exists {
			return nil, fmt.Errorf("duplicate query id %q", query.ID())
		}
		if len(query.Bytes()) == 0 || len(query.Bytes()) > transport.MaxFrameBytes {
			return nil, fmt.Errorf("query %q has invalid data", query.ID())
		}
		if _, err := query.NewResponseCollector(); err != nil {
			return nil, fmt.Errorf("query %q response collector: %w", query.ID(), err)
		}
		queries[query.ID()] = registeredRead{id: query.ID(), endpoint: query.Endpoint(), steps: []transport.Query{query}}
	}
	for _, query := range config.CompoundQueries {
		if !query.AdapterValidated() || query.ID() == "" || len(query.ID()) > transport.MaxQueryIDBytes {
			return nil, errors.New("registered compound query is not adapter-validated")
		}
		if _, exists := endpoints[query.Endpoint()]; !exists {
			return nil, fmt.Errorf("compound query %q references unregistered endpoint %q", query.ID(), query.Endpoint())
		}
		if _, exists := queries[query.ID()]; exists {
			return nil, fmt.Errorf("duplicate query id %q", query.ID())
		}
		steps := query.Steps()
		if len(steps) < 2 || len(steps) > transport.MaxCompoundSteps {
			return nil, fmt.Errorf("compound query %q has invalid step count", query.ID())
		}
		for _, step := range steps {
			if !step.AdapterValidated() || step.Endpoint() != query.Endpoint() {
				return nil, fmt.Errorf("compound query %q has invalid step %q", query.ID(), step.ID())
			}
			if _, err := step.NewResponseCollector(); err != nil {
				return nil, fmt.Errorf("compound query %q step %q response collector: %w", query.ID(), step.ID(), err)
			}
		}
		queries[query.ID()] = registeredRead{id: query.ID(), endpoint: query.Endpoint(), steps: steps}
	}
	return &Runner{transport: readOnly, clock: config.Clock, config: config, endpoints: endpoints, queries: queries, running: make(chan struct{}, 1)}, nil
}

func normalizeConfig(config *Config) error {
	if len(config.Endpoints) == 0 || len(config.Endpoints) > MaxEndpoints {
		return fmt.Errorf("endpoints must contain 1..%d entries", MaxEndpoints)
	}
	if !traceTransportPattern.MatchString(config.TraceTransport) {
		return errors.New("trace transport must be a lowercase transport kind")
	}
	if len(config.Queries)+len(config.CompoundQueries) > MaxQueries {
		return fmt.Errorf("queries may not exceed %d entries", MaxQueries)
	}
	if config.DefaultTimeout == 0 {
		config.DefaultTimeout = DefaultTimeout
	}
	if config.MaxTimeout == 0 {
		config.MaxTimeout = MaxTimeout
	}
	if config.DefaultTimeout <= 0 || config.MaxTimeout <= 0 || config.DefaultTimeout > config.MaxTimeout || config.MaxTimeout > MaxTimeout {
		return fmt.Errorf("timeouts must be positive, default no greater than maximum, and maximum no greater than %s", MaxTimeout)
	}
	if config.MaxFrames == 0 {
		config.MaxFrames = DefaultMaxFrames
	}
	if config.MaxFrames <= 0 || config.MaxFrames > MaxFrames {
		return fmt.Errorf("max frames must be in 1..%d", MaxFrames)
	}
	if config.QueueCapacity == 0 {
		config.QueueCapacity = DefaultQueueSize
	}
	if config.QueueCapacity <= 0 || config.QueueCapacity > MaxQueueCapacity || config.QueueCapacity > config.MaxFrames {
		return fmt.Errorf("queue capacity must be in 1..%d and no greater than max frames", MaxQueueCapacity)
	}
	if config.Clock == nil {
		config.Clock = systemClock{}
	}
	return nil
}

// Capabilities deliberately excludes any write, restore, persistent, or raw
// send capability. The returned slice is independent from Runner state.
func (r *Runner) Capabilities() []Capability {
	return []Capability{PassiveObservation, RegisteredQuery}
}

// Evidence is the machine-readable outcome of an evidence session. It is
// returned even when Run returns an error, so a contributor can retain trace
// records from a timeout, cancellation, or safety violation.
type Evidence struct {
	Outcome        string          `json:"outcome"`
	ObservedFrames int             `json:"observedFrames"`
	DroppedFrames  int             `json:"droppedFrames"`
	Queries        []QueryEvidence `json:"queries"`
}

type QueryEvidence struct {
	ID               string         `json:"id"`
	Matched          bool           `json:"matched"`
	ResponseSequence uint64         `json:"responseSequence,omitempty"`
	Steps            []StepEvidence `json:"steps,omitempty"`
}

// StepEvidence binds one immutable child request to its transport receipt and
// every response frame accepted by its fresh response collector. A relevant
// malformed or inconsistent frame is bound explicitly so failed sessions can
// be preserved and replayed without weakening successful-evidence checks.
type StepEvidence struct {
	ID                        string   `json:"id"`
	RequestSequence           uint64   `json:"requestSequence"`
	PriorInboundSequence      uint64   `json:"priorInboundSequence"`
	AcceptedResponseSequences []uint64 `json:"acceptedResponseSequences,omitempty"`
	RejectedResponseSequence  uint64   `json:"rejectedResponseSequence,omitempty"`
	ResponseWindowEndSequence uint64   `json:"responseWindowEndSequence,omitempty"`
	Complete                  bool     `json:"complete"`
}

type stepWindowEnd struct {
	QueryID   string `json:"queryID"`
	StepID    string `json:"stepID"`
	StepIndex int    `json:"stepIndex"`
	Outcome   string `json:"outcome"`
}

// Result contains a self-contained in-memory trace and its derived evidence.
// All byte slices retained in Records are independent of transport callbacks.
type Result struct {
	Records  []trace.Record `json:"records"`
	Evidence Evidence       `json:"evidence"`
}

// Error carries a stable session-failure code. Context cancellation is
// returned unchanged so callers can use errors.Is(err, context.Canceled).
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

const (
	ErrInvalidRequest  = "invalid-request"
	ErrUnknownEndpoint = "unknown-endpoint"
	ErrUnknownQuery    = "unknown-query"
	ErrQueueOverflow   = "queue-overflow"
	ErrFrameTooLarge   = "frame-too-large"
	ErrWrongEndpoint   = "wrong-endpoint"
	ErrFrameLimit      = "frame-limit"
	ErrTimeout         = "timeout"
	ErrListen          = "listen"
	ErrQuery           = "query"
	ErrResponse        = "response"
	ErrClose           = "close"
	ErrBusy            = "busy"
)

// Run attaches every requested listener before issuing the first query. It
// sends no raw caller data; only IDs resolved through the fixed registry reach
// transport.Query. Queries execute serially so a response cannot establish
// evidence for more than one outstanding request.
func (r *Runner) Run(ctx context.Context, request Request) (result Result, runErr error) {
	if r == nil {
		return result, probeError(ErrInvalidRequest, "runner is required")
	}
	if ctx == nil {
		return result, probeError(ErrInvalidRequest, "context is required")
	}
	// One session owns a runner at a time. This keeps an adapter-provided
	// ResponseMatcher single-threaded even when a caller invokes Run
	// concurrently.
	select {
	case r.running <- struct{}{}:
		defer func() { <-r.running }()
	default:
		return result, probeError(ErrBusy, "runner already has an active probe session")
	}
	selectedEndpoints, selectedQueries, timeout, err := r.resolve(request)
	if err != nil {
		return result, err
	}

	start := r.clock.Now()
	recorder := newRecorder(start, r.clock, r.config.TraceTransport)
	recorder.semantic("probe.started", map[string]any{"endpoints": endpointStrings(selectedEndpoints), "queries": readIDs(selectedQueries)})

	collector := newCollector(r.config.QueueCapacity, r.config.MaxFrames)
	subscriptions := make([]transport.Subscription, 0, len(selectedEndpoints))
	defer func() {
		for index := len(subscriptions) - 1; index >= 0; index-- {
			if err := subscriptions[index].Close(); err != nil && runErr == nil {
				runErr = probeError(ErrClose, "close listener: %v", err)
			}
		}
		// Listener Close is the transport's synchronization point. Draining only
		// after it returns preserves every accepted callback frame in the trace;
		// frames that could not enter the queue remain explicit DroppedFrames.
		drainCollector(collector, recorder)
		if collectorErr := collector.err(); collectorErr != nil && runErr == nil {
			runErr = collectorErr
		}
		result.Evidence.ObservedFrames = collector.observedCount()
		result.Evidence.DroppedFrames = collector.droppedCount()
		result.Evidence.Outcome = outcomeFor(runErr)
		recorder.semantic("probe.evidence", result.Evidence)
		result.Records = recorder.records()
	}()

	for _, endpoint := range selectedEndpoints {
		endpoint := endpoint
		subscription, err := r.transport.Listen(ctx, endpoint, collector.listener(endpoint, r.clock))
		if err != nil {
			if isContextError(err) {
				runErr = err
				return result, runErr
			}
			runErr = probeError(ErrListen, "listen on %q: %v", endpoint, err)
			return result, runErr
		}
		if subscription == nil {
			runErr = probeError(ErrListen, "listen on %q returned nil subscription", endpoint)
			return result, runErr
		}
		subscriptions = append(subscriptions, subscription)
	}

	result.Evidence.Queries = make([]QueryEvidence, len(selectedQueries))
	for index, query := range selectedQueries {
		evidence := &result.Evidence.Queries[index]
		*evidence = QueryEvidence{ID: query.id, Steps: make([]StepEvidence, len(query.steps))}
		for stepIndex, step := range query.steps {
			stepEvidence := &evidence.Steps[stepIndex]
			stepEvidence.ID = step.ID()
			responseCollector, err := step.NewResponseCollector()
			if err != nil {
				runErr = probeError(ErrInvalidRequest, "query %q step %q response collector: %v", query.id, step.ID(), err)
				return result, runErr
			}
			// Preserve already queued passive frames. The transport receipt below is
			// the authoritative causal boundary, including callbacks that began in
			// the narrow interval between this drain and physical send initiation.
			drainCollector(collector, recorder)
			attemptedAt := r.clock.Now()
			receipt, err := r.transport.Query(ctx, step)
			if err != nil {
				if isContextError(err) {
					runErr = err
					return result, runErr
				}
				runErr = probeError(ErrQuery, "query %q step %q: %v", query.id, step.ID(), err)
				return result, runErr
			}
			stepEvidence.PriorInboundSequence = receipt.PriorInboundSequence
			stepEvidence.RequestSequence = recorder.rawQueryAt(step.Endpoint(), step.Bytes(), attemptedAt, query.id, step.ID(), stepIndex, receipt.PriorInboundSequence)
			if runErr = r.waitForQueryStep(ctx, timeout, query.id, step, responseCollector, stepEvidence, collector, recorder); runErr != nil {
				stepEvidence.ResponseWindowEndSequence = recorder.semantic("probe.query-step-ended", stepWindowEnd{
					QueryID: query.id, StepID: step.ID(), StepIndex: stepIndex, Outcome: outcomeFor(runErr),
				})
				return result, runErr
			}
		}
		evidence.Matched = true
		lastStep := evidence.Steps[len(evidence.Steps)-1]
		evidence.ResponseSequence = lastStep.AcceptedResponseSequences[len(lastStep.AcceptedResponseSequences)-1]
	}

	// A passive-only request runs for its explicitly bounded observation window.
	if len(selectedQueries) == 0 {
		if runErr = r.observeUntil(ctx, timeout, collector, recorder); runErr != nil {
			return result, runErr
		}
	}
	result.Evidence.Outcome = "complete"
	return result, nil
}

type registeredRead struct {
	id       string
	endpoint transport.Endpoint
	steps    []transport.Query
}

func (r *Runner) resolve(request Request) ([]transport.Endpoint, []registeredRead, time.Duration, error) {
	if len(request.Observe) > MaxEndpoints || len(request.Queries) > MaxQueries {
		return nil, nil, 0, probeError(ErrInvalidRequest, "request endpoint or query count exceeds configured bounds")
	}
	timeout := request.Timeout
	if timeout == 0 {
		timeout = r.config.DefaultTimeout
	}
	if timeout <= 0 || timeout > r.config.MaxTimeout {
		return nil, nil, 0, probeError(ErrInvalidRequest, "timeout must be positive and no greater than %s", r.config.MaxTimeout)
	}

	endpointSet := make(map[transport.Endpoint]struct{}, len(request.Observe)+len(request.Queries))
	for _, endpoint := range request.Observe {
		if _, allowed := r.endpoints[endpoint]; !allowed {
			return nil, nil, 0, probeError(ErrUnknownEndpoint, "endpoint %q is not registered", endpoint)
		}
		endpointSet[endpoint] = struct{}{}
	}
	queries := make([]registeredRead, 0, len(request.Queries))
	seenQueries := make(map[string]struct{}, len(request.Queries))
	for _, id := range request.Queries {
		query, exists := r.queries[id]
		if !exists {
			return nil, nil, 0, probeError(ErrUnknownQuery, "query %q is not registered", id)
		}
		if _, duplicate := seenQueries[id]; duplicate {
			return nil, nil, 0, probeError(ErrInvalidRequest, "query %q is repeated", id)
		}
		seenQueries[id] = struct{}{}
		queries = append(queries, query)
		endpointSet[query.endpoint] = struct{}{}
	}
	if len(endpointSet) == 0 {
		return nil, nil, 0, probeError(ErrInvalidRequest, "at least one passive endpoint or registered query is required")
	}
	endpoints := make([]transport.Endpoint, 0, len(endpointSet))
	for endpoint := range endpointSet {
		endpoints = append(endpoints, endpoint)
	}
	sort.Slice(endpoints, func(i, j int) bool { return endpoints[i] < endpoints[j] })
	return endpoints, queries, timeout, nil
}

func (r *Runner) waitForQueryStep(ctx context.Context, timeout time.Duration, logicalID string, query transport.Query, responseCollector transport.ResponseCollector, evidence *StepEvidence, collector *collector, recorder *recorder) error {
	timer := r.clock.NewTimer(timeout)
	defer timer.Stop()
	for {
		if err := collector.err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-collector.signal:
			if err := collector.err(); err != nil {
				return err
			}
		case <-timer.C():
			return probeError(ErrTimeout, "query %q step %q did not produce complete evidence before %s", logicalID, query.ID(), timeout)
		case frame := <-collector.queue:
			sequence := recorder.rawInboundAt(frame.Endpoint, frame.Data, frame.At, frame.TransportSequence)
			if frame.TransportSequence <= evidence.PriorInboundSequence || frame.Endpoint != query.Endpoint() {
				continue
			}
			accepted, complete, err := responseCollector.Consume(transport.Frame{Endpoint: frame.Endpoint, Data: frame.Data, Sequence: frame.TransportSequence})
			if err != nil {
				evidence.RejectedResponseSequence = sequence
				return probeError(ErrResponse, "query %q step %q rejected response: %v", logicalID, query.ID(), err)
			}
			if complete && !accepted {
				return probeError(ErrResponse, "query %q step %q collector completed without accepting a frame", logicalID, query.ID())
			}
			if accepted {
				evidence.AcceptedResponseSequences = append(evidence.AcceptedResponseSequences, sequence)
			}
			if complete {
				evidence.Complete = true
				return nil
			}
		}
	}
}

func (r *Runner) observeUntil(ctx context.Context, timeout time.Duration, collector *collector, recorder *recorder) error {
	timer := r.clock.NewTimer(timeout)
	defer timer.Stop()
	for {
		if err := collector.err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-collector.signal:
			if err := collector.err(); err != nil {
				return err
			}
		case <-timer.C():
			return nil
		case frame := <-collector.queue:
			recorder.rawInboundAt(frame.Endpoint, frame.Data, frame.At, frame.TransportSequence)
		}
	}
}

type incoming struct {
	Endpoint          transport.Endpoint
	Data              []byte
	At                time.Time
	Ordinal           uint64
	TransportSequence uint64
}

type collector struct {
	queue  chan incoming
	signal chan struct{}

	mu       sync.Mutex
	errValue error
	observed int
	dropped  int
	max      int
	ordinal  uint64
}

func newCollector(capacity, maximum int) *collector {
	return &collector{queue: make(chan incoming, capacity), signal: make(chan struct{}, 1), max: maximum}
}

func (c *collector) listener(expected transport.Endpoint, clock Clock) transport.Listener {
	return func(frame transport.Frame) {
		if frame.Endpoint != expected {
			c.fail(probeError(ErrWrongEndpoint, "listener for %q received frame labelled %q", expected, frame.Endpoint))
			return
		}
		if len(frame.Data) == 0 || len(frame.Data) > transport.MaxFrameBytes || len(frame.Data) > trace.MaxPayloadBytes {
			c.fail(probeError(ErrFrameTooLarge, "frame on %q must contain 1..%d bytes", expected, transport.MaxFrameBytes))
			return
		}
		if frame.Sequence == 0 {
			c.fail(probeError(ErrInvalidRequest, "frame on %q is missing its transport sequence", expected))
			return
		}
		c.mu.Lock()
		if c.errValue != nil {
			c.mu.Unlock()
			return
		}
		c.observed++
		if c.observed > c.max {
			c.dropped++
			c.errValue = probeError(ErrFrameLimit, "probe observed more than %d frames", c.max)
			c.mu.Unlock()
			c.notify()
			return
		}
		c.ordinal++
		copied := incoming{Endpoint: expected, Data: append([]byte(nil), frame.Data...), At: clock.Now(), Ordinal: c.ordinal, TransportSequence: frame.Sequence}
		// Assign the ordinal and enqueue under the same mutex. Queue send is
		// nonblocking, so concurrent CoreMIDI callbacks cannot invert accepted
		// ordinal order in the trace or evidence matcher.
		select {
		case c.queue <- copied:
			c.mu.Unlock()
		default:
			c.dropped++
			if c.errValue == nil {
				c.errValue = probeError(ErrQueueOverflow, "probe queue capacity of %d frames was exceeded", cap(c.queue))
			}
			c.mu.Unlock()
			c.notify()
		}
	}
}

func (c *collector) fail(err error) {
	c.mu.Lock()
	if c.errValue == nil {
		c.errValue = err
	}
	c.mu.Unlock()
	c.notify()
}

func (c *collector) notify() {
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

func (c *collector) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.errValue
}

func (c *collector) observedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.observed
}

func (c *collector) droppedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropped
}

func (c *collector) dequeue() (incoming, bool) {
	select {
	case frame := <-c.queue:
		return frame, true
	default:
		return incoming{}, false
	}
}

func drainCollector(collector *collector, recorder *recorder) {
	for {
		frame, exists := collector.dequeue()
		if !exists {
			return
		}
		recorder.rawInboundAt(frame.Endpoint, frame.Data, frame.At, frame.TransportSequence)
	}
}

type recorder struct {
	start        time.Time
	clock        Clock
	transport    string
	next         uint64
	lastAtNanos  int64
	recordsValue []trace.Record
}

func newRecorder(start time.Time, clock Clock, transportKind string) *recorder {
	return &recorder{start: start, clock: clock, transport: transportKind}
}

func (r *recorder) semantic(kind string, value any) uint64 {
	document, err := json.Marshal(value)
	if err != nil {
		// All values in this package are concrete structs/maps. Keeping this
		// fallback valid makes trace emission total even if that changes.
		document = []byte(`{"error":"could not encode probe semantic record"}`)
	}
	return r.appendAt(trace.Record{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Semantic: &trace.Semantic{Kind: kind, Data: document}}, r.clock.Now())
}

func (r *recorder) rawAt(direction trace.Direction, endpoint transport.Endpoint, data []byte, at time.Time) uint64 {
	return r.appendAt(trace.Record{
		Schema:   trace.SchemaV0Alpha1,
		Type:     trace.RawFrameType,
		Metadata: map[string]string{"endpoint": string(endpoint)},
		Raw:      &trace.RawFrame{Transport: r.transport, Direction: direction, Data: append([]byte(nil), data...)},
	}, at)
}

func (r *recorder) rawInboundAt(endpoint transport.Endpoint, data []byte, at time.Time, transportSequence uint64) uint64 {
	return r.appendAt(trace.Record{
		Schema: trace.SchemaV0Alpha1,
		Type:   trace.RawFrameType,
		Metadata: map[string]string{
			"endpoint":          string(endpoint),
			"transportSequence": strconv.FormatUint(transportSequence, 10),
		},
		Raw: &trace.RawFrame{Transport: r.transport, Direction: trace.DeviceToHost, Data: append([]byte(nil), data...)},
	}, at)
}

func (r *recorder) rawQueryAt(endpoint transport.Endpoint, data []byte, at time.Time, queryID, stepID string, stepIndex int, priorInboundSequence uint64) uint64 {
	return r.appendAt(trace.Record{
		Schema: trace.SchemaV0Alpha1,
		Type:   trace.RawFrameType,
		Metadata: map[string]string{
			"endpoint":             string(endpoint),
			"queryID":              queryID,
			"stepID":               stepID,
			"stepIndex":            strconv.Itoa(stepIndex),
			"priorInboundSequence": strconv.FormatUint(priorInboundSequence, 10),
		},
		Raw: &trace.RawFrame{Transport: r.transport, Direction: trace.HostToDevice, Data: append([]byte(nil), data...)},
	}, at)
}

func (r *recorder) appendAt(record trace.Record, at time.Time) uint64 {
	r.next++
	relative := at.Sub(r.start)
	if relative < 0 {
		relative = 0
	}
	if relative.Nanoseconds() < r.lastAtNanos {
		relative = time.Duration(r.lastAtNanos)
	}
	record.Sequence = r.next
	record.AtNanos = relative.Nanoseconds()
	r.lastAtNanos = record.AtNanos
	r.recordsValue = append(r.recordsValue, record)
	return record.Sequence
}

func (r *recorder) records() []trace.Record {
	result := make([]trace.Record, len(r.recordsValue))
	for index, record := range r.recordsValue {
		result[index] = record
		if record.Semantic != nil {
			semantic := *record.Semantic
			semantic.Data = append([]byte(nil), record.Semantic.Data...)
			result[index].Semantic = &semantic
		}
		if record.Raw != nil {
			raw := *record.Raw
			raw.Data = append([]byte(nil), record.Raw.Data...)
			result[index].Raw = &raw
		}
	}
	return result
}

func endpointStrings(endpoints []transport.Endpoint) []string {
	result := make([]string, len(endpoints))
	for index, endpoint := range endpoints {
		result[index] = string(endpoint)
	}
	return result
}

func readIDs(queries []registeredRead) []string {
	result := make([]string, len(queries))
	for index, query := range queries {
		result[index] = query.id
	}
	return result
}

func outcomeFor(err error) string {
	if err == nil {
		return "complete"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "cancelled"
	}
	var probeErr *Error
	if errors.As(err, &probeErr) {
		return probeErr.Code
	}
	return "failed"
}

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func probeError(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
