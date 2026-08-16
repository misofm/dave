package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/misofm/dave/conformance"
	"github.com/misofm/dave/device/take5"
	"github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/probe"
	"github.com/misofm/dave/trace"
	"github.com/misofm/dave/transport"
	"github.com/misofm/dave/transport/coremidi"
	twinyamaham "github.com/misofm/dave/twin/yamaham"
	"github.com/misofm/dave/wire"
)

const exampleProfile = "../../examples/devices/novation.circuit-tracks.json"
const exampleRequest = "../../examples/requests/circuit-tracks-filter.json"

func TestRunProfileValidate(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"profile", "validate", exampleProfile}, &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "valid novation.circuit-tracks") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRunPlanPrintsDeterministicDryRun(t *testing.T) {
	args := []string{"plan", "--profile", exampleProfile, "--request", exampleRequest}
	var firstOut, firstErr bytes.Buffer
	if code := run(args, &firstOut, &firstErr); code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, firstErr.String())
	}
	var secondOut, secondErr bytes.Buffer
	if code := run(args, &secondOut, &secondErr); code != 0 {
		t.Fatalf("second run() code = %d, stderr = %q", code, secondErr.String())
	}
	if firstOut.String() != secondOut.String() {
		t.Fatal("plan JSON changed between identical invocations")
	}

	var got wire.Plan
	if err := json.Unmarshal(firstOut.Bytes(), &got); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if !got.Semantic.DryRun || got.Semantic.Executable {
		t.Fatalf("unsafe semantic flags: %#v", got.Semantic)
	}
	if len(got.Frames) != 1 || !equalInts(got.Frames[0].Bytes, []int{0xb0, 74, 64}) {
		t.Fatalf("frames = %#v", got.Frames)
	}
}

func TestRunPlanRejectsUnknownRequestField(t *testing.T) {
	requestPath := t.TempDir() + "/request.json"
	// loadRequest is tested through its public CLI boundary. The file is small
	// enough that an ordinary test helper write cannot exercise the size guard.
	if err := os.WriteFile(requestPath, []byte(`{"device":"novation.circuit-tracks","operation":"set-volatile","target":"synth.filter.frequency","surprise":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"plan", "--profile", exampleProfile, "--request", requestPath}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "unknown field") {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
}

func TestRunPlanRejectsDuplicateRequestKey(t *testing.T) {
	requestPath := t.TempDir() + "/request.json"
	document := []byte(`{"device":"novation.circuit-tracks","operation":"set-volatile","target":"synth.filter.frequency","payload":{"selector":"synth1","value":64,"value":0}}`)
	if err := os.WriteFile(requestPath, document, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"plan", "--profile", exampleProfile, "--request", requestPath}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), `duplicate object key "value"`) {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
}

func TestRunConformanceVerify(t *testing.T) {
	dir := t.TempDir()
	evidence := probe.Evidence{Outcome: "complete", ObservedFrames: 1, Queries: []probe.QueryEvidence{{
		ID: "take5.identity", Matched: true, ResponseSequence: 3,
		Steps: []probe.StepEvidence{{ID: "take5.identity", RequestSequence: 2, AcceptedResponseSequences: []uint64{3}, Complete: true}},
	}}}
	evidenceData, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	identityReply, err := take5.EncodeIdentityReply(take5.IdentityReply{DeviceID: 1, OSHigh: 2, OSMiddle: 0, OSLow: 0})
	if err != nil {
		t.Fatal(err)
	}
	var traceBuffer bytes.Buffer
	if err := trace.EncodeNDJSON(&traceBuffer, []trace.Record{
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 1, Semantic: &trace.Semantic{Kind: "probe.started", Data: []byte(`{"endpoints":["test"],"queries":["take5.identity"]}`)}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, Metadata: map[string]string{"endpoint": "test", "queryID": "take5.identity", "stepID": "take5.identity", "stepIndex": "0", "priorInboundSequence": "0"}, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.HostToDevice, Data: []byte{0xf0, 0x7e, 0x7f, 0x06, 0x01, 0xf7}}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 3, Metadata: map[string]string{"endpoint": "test", "transportSequence": "1"}, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: identityReply}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 4, Semantic: &trace.Semantic{Kind: "probe.evidence", Data: evidenceData}},
	}); err != nil {
		t.Fatal(err)
	}
	traceData := traceBuffer.Bytes()
	digest := sha256.Sum256(traceData)
	evidenceDigest := sha256.Sum256(evidenceData)
	profileData, err := os.ReadFile("../../examples/devices/sequential.take-5.json")
	if err != nil {
		t.Fatal(err)
	}
	profileDigest := sha256.Sum256(profileData)
	manifest := conformance.Manifest{
		Schema:  conformance.SchemaV0Alpha1,
		Profile: conformance.Profile{ID: "sequential.take-5", SHA256: fmt.Sprintf("%x", profileDigest)},
		Device: conformance.Device{
			Manufacturer: "Sequential", Model: "Take 5", Firmware: "2.0.0", Transport: "usb-midi",
		},
		Run:        conformance.Run{DaveVersion: "test", Mode: "read-only"},
		Provenance: conformance.Provenance{License: "CC0-1.0", Consent: true},
		Artifacts: []conformance.Artifact{
			{Path: "identity.ndjson", Role: "trace", MediaType: conformance.TraceMediaType, SHA256: fmt.Sprintf("%x", digest), Bytes: int64(len(traceData))},
			{Path: "device-profile.json", Role: "profile", MediaType: conformance.ProfileMediaType, SHA256: fmt.Sprintf("%x", profileDigest), Bytes: int64(len(profileData))},
			{Path: "evidence.json", Role: "report", MediaType: conformance.ReportMediaType, SHA256: fmt.Sprintf("%x", evidenceDigest), Bytes: int64(len(evidenceData))},
		},
		Cases: []conformance.Case{{ID: "take5.identity", Operation: "query", Outcome: "passed", Evidence: []string{"identity.ndjson", "evidence.json"}}},
	}
	document, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.ndjson"), traceData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device-profile.json"), profileData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "evidence.json"), evidenceData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, conformance.ManifestFilename), document, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"conformance", "verify", dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "1 passed, 0 failed, 0 skipped") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRunMIDIListEscapesNamesAndUsesStableEndpoint(t *testing.T) {
	original := listCoreMIDIEndpoints
	t.Cleanup(func() { listCoreMIDIEndpoints = original })
	listCoreMIDIEndpoints = func() ([]coremidi.Descriptor, error) {
		return []coremidi.Descriptor{{Endpoint: "coremidi:entity:1:source:2:destination:3", Name: "Take 5\nforged"}}, nil
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"midi", "list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "Take 5\nforged") || !strings.Contains(stdout.String(), `"Take 5\nforged"`) {
		t.Fatalf("unescaped output = %q", stdout.String())
	}
}

func TestRunConformanceCaptureUsesOnlyRegisteredQueryAndWritesBundle(t *testing.T) {
	response, err := take5.EncodeIdentityReply(take5.IdentityReply{DeviceID: 1, OSHigh: 1, OSMiddle: 2, OSLow: 3})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := transport.Endpoint("coremidi:entity:1:source:2:destination:3")
	fake := &fakeReadOnlyMIDI{endpoint: endpoint, response: response}
	original := openCoreMIDIEndpoint
	t.Cleanup(func() { openCoreMIDIEndpoint = original })
	openCoreMIDIEndpoint = func(got transport.Endpoint) (readOnlyMIDI, error) {
		if got != endpoint {
			t.Fatalf("opened endpoint = %q", got)
		}
		return fake, nil
	}
	output := filepath.Join(t.TempDir(), "take5-evidence")
	args := []string{
		"conformance", "capture",
		"--endpoint", string(endpoint),
		"--profile", "../../examples/devices/sequential.take-5.json",
		"--query", "take5.identity",
		"--firmware", "2.0.0",
		"--output", output,
		"--license", "CC0-1.0",
		"--consent-to-share",
	}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	if !fake.closed || fake.queryID != "take5.identity" {
		t.Fatalf("fake state = %#v", fake)
	}
	manifest, err := conformance.VerifyDir(output)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Cases[0].Outcome != "passed" || manifest.Device.Firmware != "2.0.0" {
		t.Fatalf("manifest = %#v", manifest)
	}
	traceFile, err := os.Open(filepath.Join(output, "probe.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	records, err := trace.DecodeNDJSON(traceFile)
	traceFile.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record.Metadata != nil && record.Metadata["endpoint"] != "endpoint-1" {
			t.Fatalf("endpoint metadata was not redacted: %#v", record.Metadata)
		}
		if record.Semantic != nil && record.Semantic.Kind == "probe.started" && bytes.Contains(record.Semantic.Data, []byte(string(endpoint))) {
			t.Fatalf("probe.started leaked endpoint: %s", record.Semantic.Data)
		}
	}
}

func TestRunConformanceCaptureExecutesIdentityPinnedYamahaRead(t *testing.T) {
	identity, err := yamaham.EncodeIdentityReply(yamaham.IdentityReply{Model: yamaham.MontageM6, VersionOffsetTenths: 21})
	if err != nil {
		t.Fatal(err)
	}
	name := append([]byte{0xf0, 0x43, 0x10, 0x7f, 0x1c, 0x0d, 0x06, 0x00, 0x00, 0x00}, []byte("Dave Performance    ")...)
	name = append(name, 0xf7)
	endpoint := transport.Endpoint("coremidi:entity:9:source:8:destination:7")
	fake := &fakeReadOnlyMIDI{endpoint: endpoint, responses: map[string][]byte{
		"montage-m.identity":              identity,
		"montage-m.performance-name.step": name,
	}}
	original := openCoreMIDIEndpoint
	t.Cleanup(func() { openCoreMIDIEndpoint = original })
	openCoreMIDIEndpoint = func(got transport.Endpoint) (readOnlyMIDI, error) {
		if got != endpoint {
			t.Fatalf("opened endpoint = %q", got)
		}
		return fake, nil
	}
	output := filepath.Join(t.TempDir(), "montage-evidence")
	args := []string{
		"conformance", "capture",
		"--endpoint", string(endpoint),
		"--profile", "../../examples/devices/yamaha.montage-m.json",
		"--query", "montage-m.current-performance-name",
		"--firmware", "3.01",
		"--output", output,
		"--license", "CC0-1.0",
		"--consent-to-share",
	}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	if got := strings.Join(fake.queryIDs, ","); got != "montage-m.identity,montage-m.performance-name.step" {
		t.Fatalf("physical query order = %q", got)
	}
	manifest, err := conformance.VerifyDir(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Cases) != 1 || manifest.Cases[0].ID != "montage-m.current-performance-name" || manifest.Cases[0].Outcome != "passed" {
		t.Fatalf("manifest cases = %#v", manifest.Cases)
	}
}

func TestRunConformanceCaptureCollectsYamahaPerformanceBulk(t *testing.T) {
	name := []byte("Bulk Performance    ")
	source, err := twinyamaham.New(yamaham.MODXM6, 10, 0, name)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := yamaham.EncodeIdentityReply(yamaham.IdentityReply{Model: yamaham.MODXM6, VersionOffsetTenths: 10})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := yamaham.PerformanceEditBufferDumpRequest(0)
	bulk, err := source.Apply(request)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := transport.Endpoint("coremidi:entity:6:source:5:destination:4")
	fake := &fakeReadOnlyMIDI{endpoint: endpoint, responseLists: map[string][][]byte{
		"modx-m.identity":              {identity},
		"modx-m.performance-bulk.step": bulk,
	}}
	original := openCoreMIDIEndpoint
	t.Cleanup(func() { openCoreMIDIEndpoint = original })
	openCoreMIDIEndpoint = func(transport.Endpoint) (readOnlyMIDI, error) { return fake, nil }
	output := filepath.Join(t.TempDir(), "modx-bulk-evidence")
	args := []string{
		"conformance", "capture",
		"--endpoint", string(endpoint),
		"--profile", "../../examples/devices/yamaha.modx-m.json",
		"--query", "modx-m.current-performance-bulk",
		"--firmware", "3.00",
		"--output", output,
		"--license", "CC0-1.0",
		"--consent-to-share",
	}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	if got := strings.Join(fake.queryIDs, ","); got != "modx-m.identity,modx-m.performance-bulk.step" {
		t.Fatalf("physical query order = %q", got)
	}
	manifest, err := conformance.VerifyDir(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Cases) != 1 || manifest.Cases[0].ID != "modx-m.current-performance-bulk" || manifest.Cases[0].Outcome != "passed" {
		t.Fatalf("manifest cases = %#v", manifest.Cases)
	}
}

func TestRunConformanceCaptureRequiresExplicitConsent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"conformance", "capture", "--endpoint", "x", "--profile", "x", "--query", "x", "--firmware", "x", "--output", "x", "--license", "x"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "personal patch data") {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
}

type fakeReadOnlyMIDI struct {
	endpoint      transport.Endpoint
	response      []byte
	responses     map[string][]byte
	responseLists map[string][][]byte
	listener      transport.Listener
	queryID       string
	queryIDs      []string
	sequence      uint64
	closed        bool
}

func (fake *fakeReadOnlyMIDI) Listen(ctx context.Context, endpoint transport.Endpoint, listener transport.Listener) (transport.Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if endpoint != fake.endpoint {
		return nil, fmt.Errorf("wrong endpoint %q", endpoint)
	}
	fake.listener = listener
	return fakeSubscription{}, nil
}

func (fake *fakeReadOnlyMIDI) Query(ctx context.Context, query transport.Query) (transport.QueryReceipt, error) {
	if err := ctx.Err(); err != nil {
		return transport.QueryReceipt{}, err
	}
	fake.queryID = query.ID()
	fake.queryIDs = append(fake.queryIDs, query.ID())
	receipt := transport.QueryReceipt{PriorInboundSequence: fake.sequence}
	responses := fake.responseLists[query.ID()]
	if responses == nil {
		response := fake.response
		if fake.responses != nil {
			response = fake.responses[query.ID()]
		}
		responses = [][]byte{response}
	}
	for _, response := range responses {
		fake.sequence++
		fake.listener(transport.Frame{Endpoint: fake.endpoint, Data: append([]byte(nil), response...), Sequence: fake.sequence})
	}
	return receipt, nil
}

func (fake *fakeReadOnlyMIDI) Close() error {
	fake.closed = true
	return nil
}

type fakeSubscription struct{}

func (fakeSubscription) Close() error { return nil }

func equalInts(left, right []int) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
