package wire

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/misofm/dave/device/circuittracks"
	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/runtime"
)

func TestBuildCircuitTracksControlChange(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	request := runtime.Request{
		ID:        "request-1",
		Device:    p.ID,
		Operation: profile.SetVolatile,
		Target:    "synth.filter.frequency",
		Payload:   json.RawMessage(`{"selector":"synth1","value":64}`),
	}

	first, err := Build(p, request)
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	second, err := Build(p, request)
	if err != nil {
		t.Fatalf("second Build() error = %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Build() is not deterministic:\nfirst: %#v\nsecond: %#v", first, second)
	}
	if !first.Semantic.DryRun {
		t.Fatal("semantic plan is not a dry run")
	}
	if len(first.Frames) != 1 {
		t.Fatalf("frame count = %d, want 1", len(first.Frames))
	}
	wantBytes := []int{0xb0, 74, 64}
	if !reflect.DeepEqual(first.Frames[0].Bytes, wantBytes) {
		t.Fatalf("frame bytes = %v, want %v", first.Frames[0].Bytes, wantBytes)
	}
}

func TestBuildCircuitTracksPatchRequestGoldenVector(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	got, err := Build(p, runtime.Request{
		Device:    p.ID,
		Operation: profile.Query,
		Target:    "synth.patch.request-current",
		Payload:   json.RawMessage(`{"part":"synth2"}`),
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	want := []int{0xf0, 0x00, 0x20, 0x29, 0x01, 0x64, 0x40, 0x01, 0xf7}
	if len(got.Frames) != 1 || !reflect.DeepEqual(got.Frames[0].Bytes, want) {
		t.Fatalf("frames = %#v, want one frame %v", got.Frames, want)
	}
}

func TestBuildTake5ReadOnlyQueryGoldenVectors(t *testing.T) {
	p, err := profile.LoadFile("../examples/devices/sequential.take-5.json")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		target  string
		payload json.RawMessage
		want    []int
	}{
		{name: "identity broadcast", target: "device.identity.request", payload: json.RawMessage(`{"deviceId":127}`), want: []int{0xf0, 0x7e, 0x7f, 0x06, 0x01, 0xf7}},
		{name: "edit buffer", target: "synth.edit-buffer.request", payload: json.RawMessage(`{}`), want: []int{0xf0, 0x01, 0x35, 0x06, 0xf7}},
		{name: "program", target: "synth.program.request", payload: json.RawMessage(`{"bank":7,"program":127}`), want: []int{0xf0, 0x01, 0x35, 0x05, 0x07, 0x7f, 0xf7}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := Build(p, runtime.Request{Device: p.ID, Operation: profile.Query, Target: test.target, Payload: test.payload})
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Frames) != 1 || !reflect.DeepEqual(got.Frames[0].Bytes, test.want) || got.Frames[0].Phase != "execute" {
				t.Fatalf("frames = %#v, want %v", got.Frames, test.want)
			}
			if got.Verification.Status != VerificationSpecifiedUncompiled || got.Verification.Compiled != nil || got.Verification.Reason == "" || got.Semantic.Executable {
				t.Fatalf("unsafe plan state = %#v", got)
			}
		})
	}
}

func TestBuildTake5QueriesRejectAmbiguousPayloads(t *testing.T) {
	p, err := profile.LoadFile("../examples/devices/sequential.take-5.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, target string
		payload      json.RawMessage
	}{
		{name: "null identity", target: "device.identity.request", payload: json.RawMessage(`{"deviceId":null}`)},
		{name: "missing program", target: "synth.program.request", payload: json.RawMessage(`{"bank":0}`)},
		{name: "null edit payload", target: "synth.edit-buffer.request", payload: json.RawMessage(`null`)},
		{name: "edit payload field", target: "synth.edit-buffer.request", payload: json.RawMessage(`{"surprise":true}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := Build(p, runtime.Request{Device: p.ID, Operation: profile.Query, Target: test.target, Payload: test.payload})
			var wireErr *Error
			if !errors.As(err, &wireErr) || wireErr.Code != ErrInvalidPayload {
				t.Fatalf("Build error = %v, want %q", err, ErrInvalidPayload)
			}
		})
	}
}

func TestBuildCircuitTracksReplaceCurrentCompilesBoundedReadback(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	patch := circuitPatchForWireTest()
	request := runtime.Request{
		ID:        "replace-synth2",
		Device:    p.ID,
		Operation: profile.SetVolatile,
		Target:    "synth.patch.replace-current",
		Payload:   replaceCurrentPayload(t, "synth2", patch),
	}

	got, err := Build(p, request)
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if !got.Semantic.DryRun || got.Semantic.Executable {
		t.Fatalf("semantic execution state = dryRun:%v executable:%v, want true/false", got.Semantic.DryRun, got.Semantic.Executable)
	}
	if got.Verification.Status != VerificationCompiled || got.Verification.Compiled == nil {
		t.Fatalf("verification = %#v, want compiled verification", got.Verification)
	}
	if len(got.Frames) != 2 {
		t.Fatalf("frame count = %d, want replacement plus readback request", len(got.Frames))
	}
	if got.Frames[0].Order != 1 || got.Frames[0].Phase != "execute" || got.Frames[0].MinimumDelayAfterMilliseconds != 20 {
		t.Fatalf("execution frame = %#v, want order 1 execute with 20ms pacing", got.Frames[0])
	}
	readback := got.Frames[1]
	if readback.Order != 2 || readback.Phase != "verify" || readback.MinimumDelayAfterMilliseconds != 20 {
		t.Fatalf("readback frame = %#v, want order 2 verify with 20ms pacing", readback)
	}
	wantReadback := []int{0xf0, 0x00, 0x20, 0x29, 0x01, 0x64, 0x40, 0x01, 0xf7}
	if !reflect.DeepEqual(readback.Bytes, wantReadback) {
		t.Fatalf("readback bytes = %v, want %v", readback.Bytes, wantReadback)
	}

	compiled := got.Verification.Compiled
	if compiled.RequestFrameOrder != 2 {
		t.Fatalf("readback request order = %d, want 2", compiled.RequestFrameOrder)
	}
	if compiled.Response.Matcher != CircuitTracksCurrentPatchPayloadMatcher || compiled.Response.MaximumBytes != 350 || compiled.Response.ExpectedPart != "synth2" || !reflect.DeepEqual(compiled.Response.ExpectedPayload, intsFromBytes(patch)) {
		t.Fatalf("response expectation = %#v", compiled.Response)
	}
	if compiled.Timeout.Milliseconds != DefaultCircuitTracksReadbackTimeoutMilliseconds || compiled.Timeout.Source != "dave-framework-default" || compiled.Timeout.Description == "" {
		t.Fatalf("timeout policy = %#v", compiled.Timeout)
	}

	response, err := circuittracks.EncodeReplaceCurrentPatch(circuittracks.Synth2, patch)
	if err != nil {
		t.Fatal(err)
	}
	if err := compiled.Response.Match(response); err != nil {
		t.Fatalf("Match(correct response) error = %v", err)
	}
}

func TestCircuitTracksReadbackMatcherRejectsWrongResponse(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	patch := circuitPatchForWireTest()
	got, err := Build(p, runtime.Request{
		Device:    p.ID,
		Operation: profile.SetVolatile,
		Target:    "synth.patch.replace-current",
		Payload:   replaceCurrentPayload(t, "synth2", patch),
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	matcher := got.Verification.Compiled.Response

	wrongPart, err := circuittracks.EncodeReplaceCurrentPatch(circuittracks.Synth1, patch)
	if err != nil {
		t.Fatal(err)
	}
	wrongPayload := append([]byte(nil), patch...)
	wrongPayload[23] ^= 1
	wrongPayloadResponse, err := circuittracks.EncodeReplaceCurrentPatch(circuittracks.Synth2, wrongPayload)
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name  string
		frame []byte
		code  string
	}{
		{name: "wrong synth part", frame: wrongPart, code: ErrUnexpectedResponsePart},
		{name: "wrong patch payload", frame: wrongPayloadResponse, code: ErrResponsePayloadMismatch},
		{name: "malformed response", frame: []byte{0xf0, 0x00, 0xf7}, code: ErrMalformedResponse},
		{name: "response exceeds explicit bound", frame: make([]byte, 351), code: ErrResponseTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := matcher.Match(test.frame)
			var matchErr *MatchError
			if !errors.As(err, &matchErr) || matchErr.Code != test.code {
				t.Fatalf("Match() error = %v, want code %q", err, test.code)
			}
		})
	}
}

func TestBuildLeavesProfileOnlyVerificationUncompiled(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	// This remains a schema-valid correlation, but Circuit Tracks current-patch
	// readback can only establish the documented payload-match correlation.
	p.Actions[1].Verification.Correlation = "request-id"
	got, err := Build(p, runtime.Request{
		Device:    p.ID,
		Operation: profile.SetVolatile,
		Target:    "synth.patch.replace-current",
		Payload:   replaceCurrentPayload(t, "synth1", circuitPatchForWireTest()),
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if got.Verification.Status != VerificationSpecifiedUncompiled || got.Verification.Compiled != nil || got.Verification.Reason == "" {
		t.Fatalf("verification = %#v, want explicitly uncompiled profile declaration", got.Verification)
	}
	if len(got.Frames) != 1 {
		t.Fatalf("frame count = %d, want no unproven verification request", len(got.Frames))
	}
}

func TestBuildNRPNPreservesFourWireFrames(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	p.Properties[1].Binding.Protocol = "midi-nrpn"
	p.Properties[1].Binding.Address = json.RawMessage(`{"parameter":4660,"channel":16}`)
	p.Properties[1].Value.Maximum = number(16383)

	got, err := Build(p, runtime.Request{
		Device:    p.ID,
		Operation: profile.SetVolatile,
		Target:    p.Properties[1].ID,
		Payload:   json.RawMessage(`{"value":16383}`),
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	want := [][]int{
		{0xbf, 99, 0x24},
		{0xbf, 98, 0x34},
		{0xbf, 6, 0x7f},
		{0xbf, 38, 0x7f},
	}
	if len(got.Frames) != len(want) {
		t.Fatalf("frame count = %d, want %d", len(got.Frames), len(want))
	}
	for index := range want {
		if got.Frames[index].Order != index+1 || !reflect.DeepEqual(got.Frames[index].Bytes, want[index]) {
			t.Fatalf("frame %d = %#v, want order %d bytes %v", index, got.Frames[index], index+1, want[index])
		}
	}
}

func TestBuildFailsClosed(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*profile.Profile)
		payload json.RawMessage
		code    string
	}{
		{
			name:    "out of profile range",
			payload: json.RawMessage(`{"selector":"synth1","value":128}`),
			code:    ErrValueOutOfRange,
		},
		{
			name: "unknown address field",
			mutate: func(p *profile.Profile) {
				p.Properties[1].Binding.Address = json.RawMessage(`{"cc":74,"channel":1,"surprise":true}`)
			},
			payload: json.RawMessage(`{"value":64}`),
			code:    ErrInvalidAddress,
		},
		{
			name: "input only transport",
			mutate: func(p *profile.Profile) {
				p.Transports[0].Direction = "input"
			},
			payload: json.RawMessage(`{"selector":"synth1","value":64}`),
			code:    runtime.ErrTransportDirection,
		},
		{
			name: "unknown protocol",
			mutate: func(p *profile.Profile) {
				p.Properties[1].Binding.Protocol = "raw-magic"
			},
			payload: json.RawMessage(`{"selector":"synth1","value":64}`),
			code:    ErrUnsupportedBinding,
		},
		{
			name: "unbounded MIDI value domain",
			mutate: func(p *profile.Profile) {
				p.Properties[1].Value.Maximum = nil
			},
			payload: json.RawMessage(`{"selector":"synth1","value":64}`),
			code:    ErrInvalidAddress,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			p := loadCircuitTracksProfile(t)
			if test.mutate != nil {
				test.mutate(p)
			}
			_, err := Build(p, runtime.Request{
				Device:    p.ID,
				Operation: profile.SetVolatile,
				Target:    "synth.filter.frequency",
				Payload:   test.payload,
			})
			var wireErr *Error
			if !errors.As(err, &wireErr) || wireErr.Code != test.code {
				t.Fatalf("Build() error = %v, want wire code %q", err, test.code)
			}
		})
	}
}

func TestBuildValidatesEveryProfileBinding(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	// Corrupt a target other than the requested one. Compiling a device profile
	// must fail as a whole; otherwise a later request could cross an unchecked
	// binding boundary.
	p.Properties[0].Binding.Protocol = "raw-magic"
	_, err := Build(p, runtime.Request{
		Device:    p.ID,
		Operation: profile.SetVolatile,
		Target:    "synth.filter.frequency",
		Payload:   json.RawMessage(`{"selector":"synth1","value":64}`),
	})
	var wireErr *Error
	if !errors.As(err, &wireErr) || wireErr.Code != ErrUnsupportedBinding {
		t.Fatalf("Build() error = %v, want wire code %q", err, ErrUnsupportedBinding)
	}
}

func TestBuildRejectsMissingOrNullMIDIValue(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		address  json.RawMessage
		payload  json.RawMessage
	}{
		{name: "CC omitted", protocol: "midi-cc", address: json.RawMessage(`{"cc":74,"channels":{"synth1":1}}`), payload: json.RawMessage(`{"selector":"synth1"}`)},
		{name: "CC null", protocol: "midi-cc", address: json.RawMessage(`{"cc":74,"channels":{"synth1":1}}`), payload: json.RawMessage(`{"selector":"synth1","value":null}`)},
		{name: "NRPN omitted", protocol: "midi-nrpn", address: json.RawMessage(`{"parameter":74,"channels":{"synth1":1}}`), payload: json.RawMessage(`{"selector":"synth1"}`)},
		{name: "NRPN null", protocol: "midi-nrpn", address: json.RawMessage(`{"parameter":74,"channels":{"synth1":1}}`), payload: json.RawMessage(`{"selector":"synth1","value":null}`)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			p := loadCircuitTracksProfile(t)
			p.Properties[1].Binding.Protocol = test.protocol
			p.Properties[1].Binding.Address = test.address
			_, err := Build(p, runtime.Request{Device: p.ID, Operation: profile.SetVolatile, Target: p.Properties[1].ID, Payload: test.payload})
			var wireErr *Error
			if !errors.As(err, &wireErr) || wireErr.Code != ErrInvalidPayload {
				t.Fatalf("Build() error = %v, want wire code %q", err, ErrInvalidPayload)
			}
		})
	}
}

func TestBuildRejectsDuplicateKeysAndOversizedPayload(t *testing.T) {
	p := loadCircuitTracksProfile(t)
	for _, test := range []struct {
		name    string
		payload json.RawMessage
	}{
		{name: "duplicate value", payload: json.RawMessage(`{"selector":"synth1","value":64,"value":0}`)},
		{name: "oversized", payload: json.RawMessage(string(make([]byte, MaxPayloadBytes+1)))},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := Build(p, runtime.Request{Device: p.ID, Operation: profile.SetVolatile, Target: "synth.filter.frequency", Payload: test.payload})
			var wireErr *Error
			if !errors.As(err, &wireErr) || wireErr.Code != ErrInvalidPayload {
				t.Fatalf("Build() error = %v, want wire code %q", err, ErrInvalidPayload)
			}
		})
	}
}

func TestStoredPatchSlotRequiresExplicitNumber(t *testing.T) {
	semantic := runtime.Plan{Target: runtime.Target{Binding: profile.Binding{
		Transport: "usb-midi",
		Protocol:  "novation-sysex",
		Address:   json.RawMessage(`{"operation":"replace-patch","payloadBytes":340}`),
	}}}
	patch := make([]byte, 340)
	for _, test := range []struct {
		name string
		slot any
	}{
		{name: "omitted"},
		{name: "null", slot: nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := map[string]any{"patch": patch}
			if test.name != "omitted" {
				payload["slot"] = test.slot
			}
			document, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			_, err = encodeCircuitTracks(semantic, runtime.Request{Operation: profile.WritePersistent, Payload: document})
			var wireErr *Error
			if !errors.As(err, &wireErr) || wireErr.Code != ErrInvalidPayload {
				t.Fatalf("encodeCircuitTracks() error = %v, want wire code %q", err, ErrInvalidPayload)
			}
		})
	}
}

func loadCircuitTracksProfile(t *testing.T) *profile.Profile {
	t.Helper()
	p, err := profile.LoadFile("../examples/devices/novation.circuit-tracks.json")
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	return p
}

func replaceCurrentPayload(t *testing.T, part string, patch []byte) json.RawMessage {
	t.Helper()
	document, err := json.Marshal(circuitReplaceCurrentPayload{Part: part, Patch: patch})
	if err != nil {
		t.Fatal(err)
	}
	return document
}

func circuitPatchForWireTest() []byte {
	patch := make([]byte, circuittracks.PatchSize)
	for index := range patch {
		patch[index] = byte(index % 128)
	}
	return patch
}

func number(value float64) *float64 { return &value }
