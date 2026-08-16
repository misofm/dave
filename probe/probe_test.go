package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	codec "github.com/misofm/dave/device/circuittracks"
	"github.com/misofm/dave/trace"
	"github.com/misofm/dave/transport"
	twincircuit "github.com/misofm/dave/twin/circuittracks"
)

const testEndpoint transport.Endpoint = "usb-midi"

func TestRunAttachesListenersBeforeQueryAndProducesEvidenceTrace(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "current-patch", []byte{0x40}, []byte{0x01, 0x02})
	fake.onQuery = func(query transport.Query) error {
		if fake.listenerCount(query.Endpoint()) == 0 {
			return errors.New("response would have been lost before listener attachment")
		}
		// This callback is synchronous with Query, but it represents a response
		// arriving after the attempt began. The trace must preserve that order.
		clock.Advance(5 * time.Millisecond)
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01, 0x02})
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})

	got, err := runner.Run(context.Background(), Request{Queries: []string{"current-patch"}})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !got.Evidence.Queries[0].Matched || got.Evidence.Outcome != "complete" || got.Evidence.ObservedFrames != 1 {
		t.Fatalf("evidence = %#v", got.Evidence)
	}
	if fake.closedCount() != 1 {
		t.Fatalf("listener closures = %d, want 1", fake.closedCount())
	}
	if err := trace.Validate(got.Records); err != nil {
		t.Fatalf("trace Validate() error = %v", err)
	}
	if len(got.Records) != 4 || got.Records[1].Raw == nil || got.Records[1].Raw.Direction != trace.HostToDevice || got.Records[2].Raw == nil || got.Records[2].Raw.Direction != trace.DeviceToHost {
		t.Fatalf("trace records = %#v", got.Records)
	}
	if got.Records[1].Raw.Transport != "usb-midi" || got.Records[1].Metadata["endpoint"] != string(testEndpoint) || got.Records[2].Raw.Transport != "usb-midi" || got.Records[2].Metadata["endpoint"] != string(testEndpoint) {
		t.Fatalf("raw trace transport/endpoint = %#v %#v", got.Records[1], got.Records[2])
	}
	if got.Records[1].AtNanos != 0 || got.Records[2].AtNanos != int64(5*time.Millisecond) {
		t.Fatalf("synchronous query timestamps = out:%d in:%d", got.Records[1].AtNanos, got.Records[2].AtNanos)
	}
}

func TestProbeTraceReplaysIntoCircuitTracksTwin(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	patch := make([]byte, codec.PatchSize)
	for index := range patch {
		patch[index] = byte(index % 128)
	}
	response, err := codec.EncodeReplaceCurrentPatch(codec.Synth1, patch)
	if err != nil {
		t.Fatal(err)
	}
	query := exactQuery(t, "current-patch", []byte{0x40}, response)
	fake.onQuery = func(query transport.Query) error {
		fake.emit(query.Endpoint(), query.Endpoint(), response)
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})
	result, err := runner.Run(context.Background(), Request{Queries: []string{"current-patch"}})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	twin, err := twincircuit.New(twincircuit.Config{}, make([]byte, codec.PatchSize), make([]byte, codec.PatchSize))
	if err != nil {
		t.Fatal(err)
	}
	if err := twin.ReplayAuthoritative(result.Records); err != nil {
		t.Fatalf("ReplayAuthoritative() error = %v", err)
	}
	got, err := twin.Patch(codec.Synth1)
	if err != nil || !bytes.Equal(got, patch) {
		t.Fatalf("replayed patch = %v, %v; want %v", got, err, patch)
	}
}

func TestRunTimeoutIsClockDrivenAndStopsListener(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "no-response", []byte{0x40}, []byte{0x01})
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{DefaultTimeout: time.Second})

	result := make(chan struct {
		result Result
		err    error
	}, 1)
	go func() {
		got, err := runner.Run(context.Background(), Request{Queries: []string{"no-response"}})
		result <- struct {
			result Result
			err    error
		}{got, err}
	}()
	<-fake.queried
	<-clock.created
	clock.Advance(time.Second)
	got := <-result
	assertProbeCode(t, got.err, ErrTimeout)
	if got.result.Evidence.Outcome != ErrTimeout || fake.closedCount() != 1 {
		t.Fatalf("result = %#v, closed = %d", got.result, fake.closedCount())
	}
}

func TestRunTimeoutClosesResponseWindowBeforeLateCloseCallback(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "late-response", []byte{0x40}, []byte{0x01})
	fake.onClose = func() {
		fake.emit(testEndpoint, testEndpoint, []byte{0x01})
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{DefaultTimeout: time.Second})
	result := make(chan struct {
		got Result
		err error
	}, 1)
	go func() {
		got, err := runner.Run(context.Background(), Request{Queries: []string{"late-response"}})
		result <- struct {
			got Result
			err error
		}{got, err}
	}()
	<-fake.queried
	<-clock.created
	clock.Advance(time.Second)
	outcome := <-result
	assertProbeCode(t, outcome.err, ErrTimeout)
	step := outcome.got.Evidence.Queries[0].Steps[0]
	if step.Complete || len(step.AcceptedResponseSequences) != 0 || step.ResponseWindowEndSequence != 3 {
		t.Fatalf("step evidence = %#v", step)
	}
	if len(outcome.got.Records) != 5 || outcome.got.Records[2].Semantic == nil ||
		outcome.got.Records[2].Semantic.Kind != "probe.query-step-ended" ||
		outcome.got.Records[3].Raw == nil || outcome.got.Records[3].Raw.Direction != trace.DeviceToHost {
		t.Fatalf("late-response trace = %#v", outcome.got.Records)
	}
}

func TestRunFailsClosedOnQueueOverflow(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "burst", []byte{0x40}, []byte{0x01})
	fake.onQuery = func(query transport.Query) error {
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{QueueCapacity: 1, MaxFrames: 2})

	got, err := runner.Run(context.Background(), Request{Queries: []string{"burst"}})
	assertProbeCode(t, err, ErrQueueOverflow)
	if got.Evidence.DroppedFrames != 1 || got.Evidence.ObservedFrames != 2 || got.Evidence.Outcome != ErrQueueOverflow {
		t.Fatalf("evidence = %#v", got.Evidence)
	}
	inbound := 0
	for _, record := range got.Records {
		if record.Raw != nil && record.Raw.Direction == trace.DeviceToHost {
			inbound++
		}
	}
	if inbound != got.Evidence.ObservedFrames-got.Evidence.DroppedFrames {
		t.Fatalf("inbound trace frames = %d, observed=%d dropped=%d", inbound, got.Evidence.ObservedFrames, got.Evidence.DroppedFrames)
	}
}

func TestCollectorPreservesOrdinalQueueOrderAcrossConcurrentCallbacks(t *testing.T) {
	const callbacks = 64

	collector := newCollector(callbacks, callbacks)
	listener := collector.listener(testEndpoint, newManualClock())
	start := make(chan struct{})
	var group sync.WaitGroup
	group.Add(callbacks)
	for index := range callbacks {
		go func(index int) {
			defer group.Done()
			<-start
			listener(transport.Frame{Endpoint: testEndpoint, Data: []byte{byte(index + 1)}, Sequence: uint64(index + 1)})
		}(index)
	}
	close(start)
	group.Wait()

	var previous uint64
	for range callbacks {
		frame, exists := collector.dequeue()
		if !exists {
			t.Fatal("collector queue ended before every callback was observed")
		}
		if frame.Ordinal <= previous {
			t.Fatalf("queue ordinals are not strictly increasing: previous=%d current=%d", previous, frame.Ordinal)
		}
		previous = frame.Ordinal
	}
	if _, exists := collector.dequeue(); exists {
		t.Fatal("collector queue contains an unexpected extra frame")
	}
}

func TestRunRejectsWrongRequestedAndReportedEndpoints(t *testing.T) {
	t.Run("unregistered requested endpoint", func(t *testing.T) {
		runner := newRunner(t, newFakeTransport(), newManualClock(), nil, Config{})
		_, err := runner.Run(context.Background(), Request{Observe: []transport.Endpoint{"other"}})
		assertProbeCode(t, err, ErrUnknownEndpoint)
	})

	t.Run("transport reports wrong endpoint", func(t *testing.T) {
		clock := newManualClock()
		fake := newFakeTransport()
		query := exactQuery(t, "mislabelled", []byte{0x40}, []byte{0x01})
		fake.onQuery = func(query transport.Query) error {
			fake.emit(query.Endpoint(), "other", []byte{0x01})
			return nil
		}
		runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})
		_, err := runner.Run(context.Background(), Request{Queries: []string{"mislabelled"}})
		assertProbeCode(t, err, ErrWrongEndpoint)
	})
}

func TestRunCancellationStopsListener(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "wait", []byte{0x40}, []byte{0x01})
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, Request{Queries: []string{"wait"}})
		result <- err
	}()
	<-fake.queried
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context cancellation", err)
	}
	if fake.closedCount() != 1 {
		t.Fatalf("listener closures = %d, want 1", fake.closedCount())
	}
}

func TestRunSupportsBoundedPassiveObservation(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	runner := newRunner(t, fake, clock, nil, Config{DefaultTimeout: time.Second})
	result := make(chan struct {
		result Result
		err    error
	}, 1)
	go func() {
		got, err := runner.Run(context.Background(), Request{Observe: []transport.Endpoint{testEndpoint}})
		result <- struct {
			result Result
			err    error
		}{got, err}
	}()
	<-fake.listened
	fake.emit(testEndpoint, testEndpoint, []byte{0x7e})
	<-clock.created
	clock.Advance(time.Second)
	got := <-result
	if got.err != nil || got.result.Evidence.Outcome != "complete" || got.result.Evidence.ObservedFrames != 1 {
		t.Fatalf("passive result = %#v, %v", got.result, got.err)
	}
	if len(got.result.Records) != 3 || got.result.Records[1].Raw == nil || got.result.Records[1].Raw.Direction != trace.DeviceToHost {
		t.Fatalf("passive trace = %#v", got.result.Records)
	}
}

func TestRunnerSerializesMatcherExecution(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "wait", []byte{0x40}, []byte{0x01})
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, Request{Queries: []string{"wait"}})
		first <- err
	}()
	<-fake.queried
	_, err := runner.Run(context.Background(), Request{Queries: []string{"wait"}})
	assertProbeCode(t, err, ErrBusy)
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first Run() error = %v", err)
	}
}

func TestRunDoesNotUseStaleQueuedResponseForNextQuery(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	first := exactQuery(t, "first", []byte{0x40}, []byte{0x01})
	second := exactQuery(t, "second", []byte{0x41}, []byte{0x02})
	fake.onQuery = func(query transport.Query) error {
		switch query.ID() {
		case "first":
			fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
			// This is a valid-looking response for the second matcher, but it
			// arrived before its query was attempted and must be trace-only.
			fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x02})
		case "second":
			fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x02})
		default:
			return fmt.Errorf("unexpected query %q", query.ID())
		}
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{first, second}, Config{})
	got, err := runner.Run(context.Background(), Request{Queries: []string{"first", "second"}})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !got.Evidence.Queries[0].Matched || !got.Evidence.Queries[1].Matched {
		t.Fatalf("query evidence = %#v", got.Evidence.Queries)
	}
	// start, q1 out, q1 response, stale q2-shaped response, q2 out,
	// q2 response, evidence: only the post-baseline frame may satisfy q2.
	if got.Evidence.Queries[1].ResponseSequence != 6 {
		t.Fatalf("second response sequence = %d, want post-query sequence 6; records=%#v", got.Evidence.Queries[1].ResponseSequence, got.Records)
	}
}

func TestRunCompoundQueryPinsOrderedStepsToFreshCausalBoundaries(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	identity := exactQuery(t, "identity-step", []byte{0x40}, []byte{0x01})
	state := exactQuery(t, "state-step", []byte{0x41}, []byte{0x02})
	compound, err := transport.NewCompoundQuery("identity-then-state", identity, state)
	if err != nil {
		t.Fatal(err)
	}
	fake.onQuery = func(query transport.Query) error {
		switch query.ID() {
		case "identity-step":
			fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
			// A state-shaped frame before the second transport receipt is stale.
			fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x02})
		case "state-step":
			fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x02})
		default:
			return fmt.Errorf("unexpected query %q", query.ID())
		}
		return nil
	}
	runner := newRunner(t, fake, clock, nil, Config{CompoundQueries: []transport.CompoundQuery{compound}})
	got, err := runner.Run(context.Background(), Request{Queries: []string{"identity-then-state"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.queries) != 2 || fake.queries[0].ID() != "identity-step" || fake.queries[1].ID() != "state-step" {
		t.Fatalf("transport queries = %#v", fake.queries)
	}
	evidence := got.Evidence.Queries[0]
	if !evidence.Matched || evidence.ResponseSequence != 6 || len(evidence.Steps) != 2 {
		t.Fatalf("compound evidence = %#v; records=%#v", evidence, got.Records)
	}
	if first := evidence.Steps[0]; !first.Complete || first.RequestSequence != 2 || first.PriorInboundSequence != 0 || !reflect.DeepEqual(first.AcceptedResponseSequences, []uint64{3}) {
		t.Fatalf("first step evidence = %#v", first)
	}
	if second := evidence.Steps[1]; !second.Complete || second.RequestSequence != 5 || second.PriorInboundSequence != 2 || !reflect.DeepEqual(second.AcceptedResponseSequences, []uint64{6}) {
		t.Fatalf("second step evidence = %#v", second)
	}
	if got.Records[4].Metadata["queryID"] != "identity-then-state" || got.Records[4].Metadata["stepID"] != "state-step" || got.Records[4].Metadata["priorInboundSequence"] != "2" {
		t.Fatalf("second request metadata = %#v", got.Records[4].Metadata)
	}
	if got.Records[5].Metadata["transportSequence"] != "3" {
		t.Fatalf("response metadata = %#v", got.Records[5].Metadata)
	}
}

func TestRunCompoundQueryNeverIssuesLaterStepWhenIdentityTimesOut(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	identity := exactQuery(t, "identity-step", []byte{0x40}, []byte{0x01})
	state := exactQuery(t, "state-step", []byte{0x41}, []byte{0x02})
	compound, err := transport.NewCompoundQuery("identity-then-state", identity, state)
	if err != nil {
		t.Fatal(err)
	}
	runner := newRunner(t, fake, clock, nil, Config{CompoundQueries: []transport.CompoundQuery{compound}, DefaultTimeout: time.Second})
	result := make(chan struct {
		got Result
		err error
	}, 1)
	go func() {
		got, err := runner.Run(context.Background(), Request{Queries: []string{"identity-then-state"}})
		result <- struct {
			got Result
			err error
		}{got, err}
	}()
	<-fake.queried
	<-clock.created
	clock.Advance(time.Second)
	outcome := <-result
	assertProbeCode(t, outcome.err, ErrTimeout)
	if len(fake.queries) != 1 || fake.queries[0].ID() != "identity-step" {
		t.Fatalf("transport issued later compound step: %#v", fake.queries)
	}
	if len(outcome.got.Evidence.Queries) != 1 || len(outcome.got.Evidence.Queries[0].Steps) != 2 || outcome.got.Evidence.Queries[0].Steps[1].RequestSequence != 0 {
		t.Fatalf("failed compound evidence = %#v", outcome.got.Evidence)
	}
}

type twoFrameResponseCollector struct {
	seenFirst bool
}

func (c *twoFrameResponseCollector) Consume(frame transport.Frame) (bool, bool, error) {
	switch {
	case bytes.Equal(frame.Data, []byte{0x10}):
		if c.seenFirst {
			return false, false, errors.New("duplicate first chunk")
		}
		c.seenFirst = true
		return true, false, nil
	case bytes.Equal(frame.Data, []byte{0x11}):
		if !c.seenFirst {
			return false, false, errors.New("final chunk arrived first")
		}
		return true, true, nil
	default:
		return false, false, nil
	}
}

func TestRunCollectingQueryRecordsEveryAcceptedFrame(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query, err := transport.NewAdapterValidatedCollectingQuery(testValidator{}, "multipart", testEndpoint, []byte{0x40}, func() transport.ResponseCollector {
		return &twoFrameResponseCollector{}
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.onQuery = func(query transport.Query) error {
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x7f})
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x10})
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x11})
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})
	got, err := runner.Run(context.Background(), Request{Queries: []string{"multipart"}})
	if err != nil {
		t.Fatal(err)
	}
	evidence := got.Evidence.Queries[0]
	if !evidence.Matched || len(evidence.Steps) != 1 || !evidence.Steps[0].Complete || !reflect.DeepEqual(evidence.Steps[0].AcceptedResponseSequences, []uint64{4, 5}) || evidence.ResponseSequence != 5 {
		t.Fatalf("multipart evidence = %#v; records=%#v", evidence, got.Records)
	}
}

func TestRunDoesNotUseFrameArrivingBeforeTransportSendBoundary(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "causal", []byte{0x40}, []byte{0x01})
	// This matching frame arrives after the runner's ordinary pre-query drain,
	// but before the transport captures its causal high-water receipt.
	fake.beforeQuery = func() {
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
	}
	fake.onQuery = func(query transport.Query) error {
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})
	got, err := runner.Run(context.Background(), Request{Queries: []string{"causal"}})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Evidence.Queries[0].Matched || got.Evidence.Queries[0].ResponseSequence != 4 {
		t.Fatalf("query evidence = %#v; records=%#v", got.Evidence.Queries, got.Records)
	}
}

func TestCloseFailureOverridesCompletedEvidence(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	fake.closeErr = errors.New("transport close failed")
	query := exactQuery(t, "complete-before-close", []byte{0x40}, []byte{0x01})
	fake.onQuery = func(query transport.Query) error {
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})
	got, err := runner.Run(context.Background(), Request{Queries: []string{"complete-before-close"}})
	assertProbeCode(t, err, ErrClose)
	if got.Evidence.Outcome != ErrClose {
		t.Fatalf("evidence outcome = %q, want close failure", got.Evidence.Outcome)
	}
}

func TestCloseTimeOverflowOverridesCompletedEvidence(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "complete-before-close-overflow", []byte{0x40}, []byte{0x01})
	fake.onQuery = func(query transport.Query) error {
		fake.emit(query.Endpoint(), query.Endpoint(), []byte{0x01})
		return nil
	}
	fake.onClose = func() {
		fake.emit(testEndpoint, testEndpoint, []byte{0x02})
		fake.emit(testEndpoint, testEndpoint, []byte{0x03})
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{QueueCapacity: 1, MaxFrames: 3})
	got, err := runner.Run(context.Background(), Request{Queries: []string{"complete-before-close-overflow"}})
	assertProbeCode(t, err, ErrQueueOverflow)
	if got.Evidence.Outcome != ErrQueueOverflow || got.Evidence.DroppedFrames != 1 || got.Evidence.ObservedFrames != 3 {
		t.Fatalf("evidence = %#v", got.Evidence)
	}
}

func TestRunCopiesCallbackBytes(t *testing.T) {
	clock := newManualClock()
	fake := newFakeTransport()
	query := exactQuery(t, "copy", []byte{0x40}, []byte{0x01, 0x02})
	fake.onQuery = func(query transport.Query) error {
		buffer := []byte{0x01, 0x02}
		fake.emit(query.Endpoint(), query.Endpoint(), buffer)
		buffer[0] = 0x7f
		return nil
	}
	runner := newRunner(t, fake, clock, []transport.Query{query}, Config{})

	got, err := runner.Run(context.Background(), Request{Queries: []string{"copy"}})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !bytes.Equal(got.Records[2].Raw.Data, []byte{0x01, 0x02}) {
		t.Fatalf("trace callback data was aliased: %v", got.Records[2].Raw.Data)
	}
	got.Records[2].Raw.Data[0] = 0x55
	if !bytes.Equal(fake.queries[0].Bytes(), []byte{0x40}) {
		t.Fatalf("query bytes were aliased: %v", fake.queries[0].Bytes())
	}
}

func TestReadOnlyCapabilityAndRegistryBounds(t *testing.T) {
	fake := newFakeTransport()
	runner := newRunner(t, fake, newManualClock(), nil, Config{})
	if got, want := runner.Capabilities(), []Capability{PassiveObservation, RegisteredQuery}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}
	readOnlyType := reflect.TypeOf((*transport.ReadOnly)(nil)).Elem()
	for _, forbidden := range []string{"Write", "Send", "Restore", "WritePersistent"} {
		if _, found := readOnlyType.MethodByName(forbidden); found {
			t.Fatalf("read-only transport exposes forbidden method %q", forbidden)
		}
	}
	if _, err := New(fake, Config{Endpoints: []transport.Endpoint{testEndpoint}, MaxFrames: MaxFrames + 1}); err == nil {
		t.Fatal("New() accepted oversized max frame limit")
	}
	if _, err := transport.NewAdapterValidatedQuery(nil, "bad", testEndpoint, []byte{1}, exactMatcher([]byte{1})); err == nil {
		t.Fatal("NewAdapterValidatedQuery() accepted missing adapter validator")
	}
}

func exactQuery(t *testing.T, id string, request, response []byte) transport.Query {
	t.Helper()
	query, err := transport.NewAdapterValidatedQuery(testValidator{}, id, testEndpoint, request, exactMatcher(response))
	if err != nil {
		t.Fatal(err)
	}
	return query
}

type testValidator struct{}

func (testValidator) ValidateReadOnlyQuery(endpoint transport.Endpoint, data []byte) error {
	if endpoint != testEndpoint || len(data) == 0 || (data[0] != 0x40 && data[0] != 0x41) {
		return errors.New("not a registered test read-only query")
	}
	return nil
}

func exactMatcher(want []byte) transport.ResponseMatcher {
	return func(frame transport.Frame) error {
		if !bytes.Equal(frame.Data, want) {
			return fmt.Errorf("got %v, want %v", frame.Data, want)
		}
		return nil
	}
}

func newRunner(t *testing.T, readOnly transport.ReadOnly, clock Clock, queries []transport.Query, config Config) *Runner {
	t.Helper()
	if config.TraceTransport == "" {
		config.TraceTransport = "usb-midi"
	}
	if config.Endpoints == nil {
		config.Endpoints = []transport.Endpoint{testEndpoint}
	}
	config.Queries = queries
	config.Clock = clock
	runner, err := New(readOnly, config)
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func assertProbeCode(t *testing.T, err error, want string) {
	t.Helper()
	var probeErr *Error
	if !errors.As(err, &probeErr) || probeErr.Code != want {
		t.Fatalf("error = %v, want probe code %q", err, want)
	}
}

type fakeTransport struct {
	mu          sync.Mutex
	listeners   map[transport.Endpoint]map[*fakeSubscription]transport.Listener
	queries     []transport.Query
	onQuery     func(transport.Query) error
	beforeQuery func()
	queried     chan struct{}
	listened    chan struct{}
	closed      int
	closeErr    error
	onClose     func()
	sequence    uint64
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{listeners: make(map[transport.Endpoint]map[*fakeSubscription]transport.Listener), queried: make(chan struct{}, 16), listened: make(chan struct{}, 16)}
}

func (f *fakeTransport) Listen(ctx context.Context, endpoint transport.Endpoint, listener transport.Listener) (transport.Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if listener == nil {
		return nil, errors.New("listener required")
	}
	subscription := &fakeSubscription{transport: f, endpoint: endpoint}
	f.mu.Lock()
	if f.listeners[endpoint] == nil {
		f.listeners[endpoint] = make(map[*fakeSubscription]transport.Listener)
	}
	f.listeners[endpoint][subscription] = listener
	f.mu.Unlock()
	f.listened <- struct{}{}
	return subscription, nil
}

func (f *fakeTransport) Query(ctx context.Context, query transport.Query) (transport.QueryReceipt, error) {
	if err := ctx.Err(); err != nil {
		return transport.QueryReceipt{}, err
	}
	f.mu.Lock()
	before := f.beforeQuery
	f.mu.Unlock()
	if before != nil {
		before()
	}
	f.mu.Lock()
	receipt := transport.QueryReceipt{PriorInboundSequence: f.sequence}
	f.queries = append(f.queries, query)
	hook := f.onQuery
	f.mu.Unlock()
	f.queried <- struct{}{}
	if hook != nil {
		return receipt, hook(query)
	}
	return receipt, nil
}

func (f *fakeTransport) emit(listenerEndpoint, reportedEndpoint transport.Endpoint, data []byte) {
	f.mu.Lock()
	f.sequence++
	sequence := f.sequence
	listeners := make([]transport.Listener, 0, len(f.listeners[listenerEndpoint]))
	for _, listener := range f.listeners[listenerEndpoint] {
		listeners = append(listeners, listener)
	}
	f.mu.Unlock()
	for _, listener := range listeners {
		listener(transport.Frame{Endpoint: reportedEndpoint, Data: data, Sequence: sequence})
	}
}

func (f *fakeTransport) listenerCount(endpoint transport.Endpoint) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.listeners[endpoint])
}

func (f *fakeTransport) closedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

type fakeSubscription struct {
	transport *fakeTransport
	endpoint  transport.Endpoint
	once      sync.Once
}

func (s *fakeSubscription) Close() error {
	s.once.Do(func() {
		s.transport.mu.Lock()
		hook := s.transport.onClose
		s.transport.mu.Unlock()
		if hook != nil {
			hook()
		}
		s.transport.mu.Lock()
		delete(s.transport.listeners[s.endpoint], s)
		s.transport.closed++
		s.transport.mu.Unlock()
	})
	return s.transport.closeErr
}

type manualClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*manualTimer
	created chan struct{}
}

func newManualClock() *manualClock {
	return &manualClock{now: time.Unix(0, 0), created: make(chan struct{}, 16)}
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) NewTimer(duration time.Duration) Timer {
	c.mu.Lock()
	timer := &manualTimer{clock: c, deadline: c.now.Add(duration), channel: make(chan time.Time, 1)}
	c.timers = append(c.timers, timer)
	c.mu.Unlock()
	c.created <- struct{}{}
	return timer
}

func (c *manualClock) Advance(duration time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(duration)
	ready := make([]*manualTimer, 0)
	for _, timer := range c.timers {
		if !timer.stopped && !timer.fired && !timer.deadline.After(c.now) {
			timer.fired = true
			ready = append(ready, timer)
		}
	}
	now := c.now
	c.mu.Unlock()
	for _, timer := range ready {
		timer.channel <- now
	}
}

type manualTimer struct {
	clock    *manualClock
	deadline time.Time
	channel  chan time.Time
	stopped  bool
	fired    bool
}

func (t *manualTimer) C() <-chan time.Time { return t.channel }

func (t *manualTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped || t.fired {
		return false
	}
	t.stopped = true
	return true
}
