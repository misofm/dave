package circuittracks

import (
	"bytes"
	"strings"
	"testing"
	"time"

	codec "github.com/misofm/dave/device/circuittracks"
	"github.com/misofm/dave/trace"
)

func TestTwinCurrentPatchRequestAndReplaceGolden(t *testing.T) {
	initial1 := patch(1)
	initial2 := patch(2)
	twin, err := New(Config{MinimumSpacing: 20 * time.Millisecond}, initial1, initial2)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	request, _ := codec.CurrentPatchRequest(codec.Synth2)
	responses, err := twin.Apply(0, request)
	if err != nil {
		t.Fatalf("Apply(request) error = %v", err)
	}
	wantResponse, _ := codec.EncodeReplaceCurrentPatch(codec.Synth2, initial2)
	if len(responses) != 1 || !bytes.Equal(responses[0], wantResponse) {
		t.Fatalf("responses = % X, want % X", responses, wantResponse)
	}

	replacement := patch(7)
	frame, _ := codec.EncodeReplaceCurrentPatch(codec.Synth1, replacement)
	if responses, err := twin.Apply(20*time.Millisecond, frame); err != nil || len(responses) != 0 {
		t.Fatalf("Apply(replace) = %#v, %v", responses, err)
	}
	got, err := twin.Patch(codec.Synth1)
	if err != nil || !bytes.Equal(got, replacement) {
		t.Fatalf("Patch() = % X, %v; want % X", got, err, replacement)
	}
}

func TestTwinRejectsPacingStoredAndUnknownFrames(t *testing.T) {
	twin, err := New(Config{MinimumSpacing: 20 * time.Millisecond}, patch(1), patch(2))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	request, _ := codec.CurrentPatchRequest(codec.Synth1)
	if _, err := twin.Apply(0, request); err != nil {
		t.Fatalf("first Apply() error = %v", err)
	}
	if _, err := twin.Apply(19*time.Millisecond, request); err == nil || !strings.Contains(err.Error(), "pacing") {
		t.Fatalf("pacing Apply() error = %v", err)
	}
	twin.Reconnect()
	stored, _ := codec.EncodeReplaceStoredPatch(0, patch(4))
	if _, err := twin.Apply(0, stored); err == nil || !strings.Contains(err.Error(), "stored patch writes") {
		t.Fatalf("stored Apply() error = %v", err)
	}
	twin.Reconnect()
	if _, err := twin.Apply(0, []byte{0xf0, 0x7d, 0xf7}); err == nil {
		t.Fatal("unknown Apply() error = nil")
	}
}

func TestTwinCopiesInputOutputAndReplayAuthoritative(t *testing.T) {
	initial := patch(1)
	twin, err := New(Config{}, initial, patch(2))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	initial[0] = 99
	got, _ := twin.Patch(codec.Synth1)
	if got[0] != 1 {
		t.Fatalf("initial input aliased: %d", got[0])
	}
	got[0] = 77
	again, _ := twin.Patch(codec.Synth1)
	if again[0] != 1 {
		t.Fatalf("Patch output aliased: %d", again[0])
	}

	authoritative := patch(9)
	frame, _ := codec.EncodeReplaceCurrentPatch(codec.Synth2, authoritative)
	records := []trace.Record{
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 1, AtNanos: 0, Semantic: &trace.Semantic{Kind: "ignored", Data: []byte(`null`)}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, AtNanos: 1, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.HostToDevice, Data: frame}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 3, AtNanos: 2, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: frame}},
	}
	twin.Reconnect()
	if err := twin.ReplayAuthoritative(records); err != nil {
		t.Fatalf("ReplayAuthoritative() error = %v", err)
	}
	got, _ = twin.Patch(codec.Synth2)
	if !bytes.Equal(got, authoritative) {
		t.Fatalf("replayed patch = % X, want % X", got, authoritative)
	}
}

func TestReplayAuthoritativeIsTransactional(t *testing.T) {
	twin, err := New(Config{}, patch(1), patch(2))
	if err != nil {
		t.Fatal(err)
	}
	updated := patch(9)
	valid, _ := codec.EncodeReplaceCurrentPatch(codec.Synth1, updated)
	records := []trace.Record{
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 1, AtNanos: 0, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: valid}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, AtNanos: 1, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: []byte{0xf0, 0x7d, 0xf7}}},
	}
	before, _ := twin.Patch(codec.Synth1)
	if err := twin.ReplayAuthoritative(records); err == nil {
		t.Fatal("ReplayAuthoritative accepted malformed second frame")
	}
	after, _ := twin.Patch(codec.Synth1)
	if !bytes.Equal(before, after) {
		t.Fatal("failed replay partially mutated Circuit Tracks twin")
	}
}

func FuzzTwinApply(f *testing.F) {
	request, _ := codec.CurrentPatchRequest(codec.Synth1)
	f.Add(request)
	f.Add([]byte{0xf0, 0x7d, 0xf7})
	f.Fuzz(func(t *testing.T, frame []byte) {
		twin, err := New(Config{}, patch(1), patch(2))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = twin.Apply(0, frame)
	})
}

func patch(seed byte) []byte {
	result := make([]byte, codec.PatchSize)
	for index := range result {
		result[index] = byte((int(seed) + index) & 0x7f)
	}
	return result
}
