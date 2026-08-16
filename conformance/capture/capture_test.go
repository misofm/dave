package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/misofm/dave/conformance"
	"github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/probe"
	"github.com/misofm/dave/probe/catalog"
	"github.com/misofm/dave/trace"
)

func TestWriteBundleProducesOfflineVerifiableEvidence(t *testing.T) {
	parent := t.TempDir()
	directory := filepath.Join(parent, "bundle")
	profileDocument := []byte(validProfile)
	input := validInput(profileDocument)

	manifest, err := WriteBundle(directory, input)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Cases[0].Outcome != "passed" || manifest.Cases[0].ID != "take5.identity" {
		t.Fatalf("cases = %#v", manifest.Cases)
	}
	verified, err := conformance.VerifyDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Profile.ID != "sequential.take-5" || len(verified.Artifacts) != 3 {
		t.Fatalf("verified manifest = %#v", verified)
	}
	for _, name := range []string{ProfileFilename, TraceFilename, EvidenceFilename, conformance.ManifestFilename} {
		info, err := os.Stat(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o", name, info.Mode().Perm())
		}
	}
	mode, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	if mode.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode = %o", mode.Mode().Perm())
	}
}

func TestWriteBundleRefusesExistingDirectory(t *testing.T) {
	directory := t.TempDir()
	_, err := WriteBundle(directory, validInput([]byte(validProfile)))
	if err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("error = %v", err)
	}
}

func TestWriteBundleRejectsMismatchedProfileBeforeCreatingDirectory(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "bundle")
	input := validInput([]byte(validProfile))
	input.ProfileID = "wrong.profile"
	if _, err := WriteBundle(directory, input); err == nil {
		t.Fatal("expected mismatched profile error")
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory stat error = %v", err)
	}
}

func TestWriteBundleRejectsMismatchedDeviceBeforeCreatingDirectory(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "bundle")
	input := validInput([]byte(validProfile))
	input.Device.Manufacturer = "Yamaha"
	input.Device.Model = "MOTIF XF"
	if _, err := WriteBundle(directory, input); err == nil || !strings.Contains(err.Error(), "does not match profile") {
		t.Fatalf("WriteBundle error = %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory stat error = %v", err)
	}
}

func TestWriteBundleRejectsEvidenceReportThatDiffersFromTrace(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "bundle")
	input := validInput([]byte(validProfile))
	input.Evidence.ObservedFrames++
	if _, err := WriteBundle(directory, input); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("WriteBundle error = %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory stat error = %v", err)
	}
}

func TestWriteBundlePreservesFailedQueryEvidence(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "bundle")
	input := validInput([]byte(validProfile))
	input.Evidence.Outcome = "timeout"
	input.Evidence.Queries[0].Matched = false
	input.Evidence.Queries[0].ResponseSequence = 0
	input.Evidence.Queries[0].Steps[0].AcceptedResponseSequences = nil
	input.Evidence.Queries[0].Steps[0].Complete = false
	input.Evidence.Queries[0].Steps[0].ResponseWindowEndSequence = 3
	evidence, err := json.Marshal(input.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	terminal := input.Records[len(input.Records)-1]
	terminal.Sequence = 5
	terminal.Semantic.Data = evidence
	lateResponse := input.Records[2]
	lateResponse.Sequence = 4
	input.Records = append(append(input.Records[:2:2], trace.Record{
		Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 3,
		Semantic: &trace.Semantic{Kind: "probe.query-step-ended", Data: []byte(`{"queryID":"take5.identity","stepID":"take5.identity","stepIndex":0,"outcome":"timeout"}`)},
	}), lateResponse, terminal)
	manifest, err := WriteBundle(directory, input)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Cases[0].Outcome != "failed" {
		t.Fatalf("case = %#v", manifest.Cases[0])
	}
}

func TestWriteBundlePreservesRejectedYamahaIdentity(t *testing.T) {
	profileDocument, err := os.ReadFile("../../examples/devices/yamaha.montage-m.json")
	if err != nil {
		t.Fatal(err)
	}
	wrongFamily, err := yamaham.EncodeIdentityReply(yamaham.IdentityReply{Model: yamaham.MODXM6, VersionOffsetTenths: 10})
	if err != nil {
		t.Fatal(err)
	}
	evidence := probe.Evidence{Outcome: probe.ErrResponse, ObservedFrames: 1, Queries: []probe.QueryEvidence{{
		ID: catalog.MontageMCurrentPerformanceName,
		Steps: []probe.StepEvidence{
			{ID: catalog.MontageMIdentityQuery, RequestSequence: 2, RejectedResponseSequence: 3, ResponseWindowEndSequence: 4},
			{ID: "montage-m.performance-name.step"},
		},
	}}}
	document, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	input := Input{
		ProfileDocument: profileDocument,
		ProfileID:       "yamaha.montage-m",
		Device: conformance.Device{
			Manufacturer: "Yamaha", Model: "MONTAGE M", Firmware: "unknown", Transport: "coremidi",
		},
		DaveVersion: "test",
		Provenance:  conformance.Provenance{Contributor: "tester", License: "CC0-1.0", Consent: true},
		Records: []trace.Record{
			{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 1, Semantic: &trace.Semantic{Kind: "probe.started", Data: []byte(`{"endpoints":["endpoint-1"],"queries":["montage-m.current-performance-name"]}`)}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, Metadata: map[string]string{"endpoint": "endpoint-1", "queryID": catalog.MontageMCurrentPerformanceName, "stepID": catalog.MontageMIdentityQuery, "stepIndex": "0", "priorInboundSequence": "0"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.HostToDevice, Data: yamaham.IdentityRequest()}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 3, Metadata: map[string]string{"endpoint": "endpoint-1", "transportSequence": "1"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.DeviceToHost, Data: wrongFamily}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 4, Semantic: &trace.Semantic{Kind: "probe.query-step-ended", Data: []byte(`{"queryID":"montage-m.current-performance-name","stepID":"montage-m.identity","stepIndex":0,"outcome":"response"}`)}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 5, Semantic: &trace.Semantic{Kind: "probe.evidence", Data: document}},
		},
		Evidence: evidence,
	}
	directory := filepath.Join(t.TempDir(), "yamaha-rejected")
	manifest, err := WriteBundle(directory, input)
	if err != nil {
		t.Fatalf("WriteBundle rejected authentic failed evidence: %v", err)
	}
	if len(manifest.Cases) != 1 || manifest.Cases[0].Outcome != "failed" {
		t.Fatalf("case = %#v", manifest.Cases)
	}
	if _, err := conformance.VerifyDir(directory); err != nil {
		t.Fatalf("VerifyDir rejected authentic failed evidence: %v", err)
	}
}

func TestWriteBundleDoesNotPassMatchedQueryWhenSessionFailed(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "bundle")
	input := validInput([]byte(validProfile))
	input.Evidence.Outcome = probe.ErrClose
	evidence, err := json.Marshal(input.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	input.Records[len(input.Records)-1].Semantic.Data = evidence
	manifest, err := WriteBundle(directory, input)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Cases[0].Outcome != "failed" {
		t.Fatalf("case = %#v", manifest.Cases[0])
	}
}

func TestWriteBundlePreservesFrameLimitEvidence(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "bundle")
	input := validInput([]byte(validProfile))
	input.Evidence.Outcome = probe.ErrFrameLimit
	input.Evidence.ObservedFrames = 2
	input.Evidence.DroppedFrames = 1
	evidence, err := json.Marshal(input.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	input.Records[len(input.Records)-1].Semantic.Data = evidence
	manifest, err := WriteBundle(directory, input)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Cases[0].Outcome != "failed" {
		t.Fatalf("case = %#v", manifest.Cases[0])
	}
	if _, err := conformance.VerifyDir(directory); err != nil {
		t.Fatal(err)
	}
}

func validInput(profileDocument []byte) Input {
	evidence := probe.Evidence{
		Outcome: "complete", ObservedFrames: 1,
		Queries: []probe.QueryEvidence{{
			ID: "take5.identity", Matched: true, ResponseSequence: 3,
			Steps: []probe.StepEvidence{{ID: "take5.identity", RequestSequence: 2, AcceptedResponseSequences: []uint64{3}, Complete: true}},
		}},
	}
	semantic, err := json.Marshal(evidence)
	if err != nil {
		panic(err)
	}
	return Input{
		ProfileDocument: profileDocument,
		ProfileID:       "sequential.take-5",
		Device: conformance.Device{
			Manufacturer: "Sequential", Model: "Take 5", Firmware: "unknown", Transport: "coremidi",
		},
		DaveVersion: "test",
		Provenance:  conformance.Provenance{Contributor: "tester", License: "CC0-1.0", Consent: true},
		Records: []trace.Record{
			{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 1, Semantic: &trace.Semantic{Kind: "probe.started", Data: []byte(`{"endpoints":["test"],"queries":["take5.identity"]}`)}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, Metadata: map[string]string{"endpoint": "test", "queryID": "take5.identity", "stepID": "take5.identity", "stepIndex": "0", "priorInboundSequence": "0"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.HostToDevice, Data: []byte{0xf0, 0x7e, 0x7f, 0x06, 0x01, 0xf7}}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 3, Metadata: map[string]string{"endpoint": "test", "transportSequence": "1"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.DeviceToHost, Data: []byte{0xf0, 0x7e, 0x01, 0x06, 0x02, 0x01, 0x35, 0x01, 0x00, 0x00, 0x01, 0x02, 0x03, 0xf7}}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 4, Semantic: &trace.Semantic{Kind: "probe.evidence", Data: semantic}},
		},
		Evidence: evidence,
	}
}

func TestEvidenceJSONIsIndependent(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "bundle")
	input := validInput([]byte(validProfile))
	manifest, err := WriteBundle(directory, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Evidence.Queries[0].ID = "mutated"
	document, err := os.ReadFile(filepath.Join(directory, EvidenceFilename))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(document, []byte("mutated")) || manifest.Cases[0].ID != "take5.identity" {
		t.Fatal("bundle aliases caller evidence")
	}
}

const validProfile = `{
  "schema":"urn:dave:device-profile:v0alpha1",
  "id":"sequential.take-5",
  "manufacturer":"Sequential",
  "model":"Take 5",
  "coverage":{"level":"partial","confidence":"spec-validated","sources":[{"title":"manual","url":"https://example.com/manual.pdf","kind":"manufacturer"}]},
  "transports":[{"id":"usb-midi","kind":"midi1","direction":"duplex"}],
  "stateScopes":[{"id":"device.identity","class":"runtime","authority":"device-owned","operations":["query"]}],
  "actions":[{"id":"device.identity.request","scope":"device.identity","operations":["query"],"binding":{"transport":"usb-midi","protocol":"sequential-take5-sysex","address":{"operation":"identity-request"}}}]
}`
