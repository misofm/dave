package conformance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dlclark/regexp2"
	"github.com/misofm/dave/device/take5"
	"github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/probe"
	"github.com/misofm/dave/probe/catalog"
	deviceprofile "github.com/misofm/dave/profile"
	"github.com/misofm/dave/trace"
	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

func validManifest(data []byte) Manifest {
	hash := sha256.Sum256(data)
	profileHash := sha256.Sum256([]byte(validProfileDocument))
	report := validEvidenceReportData()
	reportHash := sha256.Sum256(report)
	return Manifest{
		Schema:  SchemaV0Alpha1,
		Profile: Profile{ID: "sequential.take-5", SHA256: hex.EncodeToString(profileHash[:])},
		Device: Device{
			Manufacturer: "Sequential", Model: "Take 5", Firmware: "2.0.0", Transport: "usb-midi",
		},
		Run:        Run{DaveVersion: "v0.0.0-test", Mode: "read-only"},
		Provenance: Provenance{Contributor: "anonymous", License: "CC0-1.0", Consent: true},
		Artifacts: []Artifact{
			{Path: "traces/identity.ndjson", Role: "trace", MediaType: TraceMediaType, SHA256: hex.EncodeToString(hash[:]), Bytes: int64(len(data))},
			{Path: "device-profile.json", Role: "profile", MediaType: ProfileMediaType, SHA256: hex.EncodeToString(profileHash[:]), Bytes: int64(len(validProfileDocument))},
			{Path: "evidence.json", Role: "report", MediaType: ReportMediaType, SHA256: hex.EncodeToString(reportHash[:]), Bytes: int64(len(report))},
		},
		Cases: []Case{{ID: "take5.identity", Operation: "query", Outcome: "passed", Evidence: []string{"traces/identity.ndjson", "evidence.json"}}},
	}
}

func TestVerifyDir(t *testing.T) {
	dir := t.TempDir()
	data := validTraceData(t)
	manifest := validManifest(data)
	if err := os.Mkdir(filepath.Join(dir, "traces"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traces", "identity.ndjson"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device-profile.json"), []byte(validProfileDocument), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "evidence.json"), validEvidenceReportData(), 0o644); err != nil {
		t.Fatal(err)
	}
	document, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename), document, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := VerifyDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Device.Firmware != "2.0.0" {
		t.Fatalf("firmware = %q", got.Device.Firmware)
	}
}

func TestVerifyDirRejectsProfileWithWrongID(t *testing.T) {
	dir := t.TempDir()
	data := validTraceData(t)
	badProfile := strings.Replace(validProfileDocument, "sequential.take-5", "sequential.wrong", 1)
	manifest := validManifest(data)
	digest := sha256.Sum256([]byte(badProfile))
	manifest.Profile.SHA256 = hex.EncodeToString(digest[:])
	manifest.Artifacts[1].SHA256 = manifest.Profile.SHA256
	manifest.Artifacts[1].Bytes = int64(len(badProfile))
	if err := os.Mkdir(filepath.Join(dir, "traces"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traces", "identity.ndjson"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device-profile.json"), []byte(badProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	document, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename), document, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyDir(dir); err == nil || !strings.Contains(err.Error(), "does not match manifest id") {
		t.Fatalf("VerifyDir error = %v", err)
	}
}

func TestLoadRejectsUnsafeOrAmbiguousManifest(t *testing.T) {
	base := validManifest([]byte("trace\n"))
	tests := map[string]func(*Manifest){
		"write mode":           func(m *Manifest) { m.Run.Mode = "volatile-write" },
		"missing consent":      func(m *Manifest) { m.Provenance.Consent = false },
		"path traversal":       func(m *Manifest) { m.Artifacts[0].Path = "../trace"; m.Cases[0].Evidence[0] = "../trace" },
		"absolute path":        func(m *Manifest) { m.Artifacts[0].Path = "/tmp/trace"; m.Cases[0].Evidence[0] = "/tmp/trace" },
		"missing evidence":     func(m *Manifest) { m.Cases[0].Evidence = nil },
		"bad digest":           func(m *Manifest) { m.Artifacts[0].SHA256 = strings.Repeat("A", 64) },
		"mutating operation":   func(m *Manifest) { m.Cases[0].Operation = "factory-reset" },
		"terminal injection":   func(m *Manifest) { m.Device.Manufacturer = "ACME\nFORGED" },
		"missing profile file": func(m *Manifest) { m.Artifacts = m.Artifacts[:1] },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			manifest := base
			manifest.Artifacts = append([]Artifact(nil), base.Artifacts...)
			manifest.Cases = append([]Case(nil), base.Cases...)
			manifest.Cases[0].Evidence = append([]string(nil), base.Cases[0].Evidence...)
			mutate(&manifest)
			document, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Load(bytes.NewReader(document)); err == nil {
				t.Fatal("Load succeeded")
			}
		})
	}
}

func TestVerifyDirRejectsMalformedTraceAndUnsupportedClaim(t *testing.T) {
	t.Run("malformed trace", func(t *testing.T) {
		dir := t.TempDir()
		data := []byte("not-json\n")
		manifest := validManifest(data)
		writeBundleFixture(t, dir, data, manifest)
		if _, err := VerifyDir(dir); err == nil || !strings.Contains(err.Error(), "trace") {
			t.Fatalf("VerifyDir error = %v", err)
		}
	})
	t.Run("claim contradicts trace", func(t *testing.T) {
		dir := t.TempDir()
		data := validTraceData(t)
		manifest := validManifest(data)
		manifest.Cases[0].Outcome = "failed"
		writeBundleFixture(t, dir, data, manifest)
		if _, err := VerifyDir(dir); err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("VerifyDir error = %v", err)
		}
	})
}

func TestVerifyDirRejectsOutboundFrameOutsideRegisteredQuery(t *testing.T) {
	records, err := trace.DecodeNDJSON(bytes.NewReader(validTraceData(t)))
	if err != nil {
		t.Fatal(err)
	}
	// A valid MIDI CC mutation must never be accepted under the identity-query
	// recipe merely because a syntactically valid identity response follows it.
	records[1].Raw.Data = []byte{0xb0, 74, 0}
	var document bytes.Buffer
	if err := trace.EncodeNDJSON(&document, records); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	manifest := validManifest(document.Bytes())
	writeBundleFixture(t, dir, document.Bytes(), manifest)
	if _, err := VerifyDir(dir); err == nil || !strings.Contains(err.Error(), "outbound frame does not match fixed recipe") {
		t.Fatalf("VerifyDir error = %v", err)
	}
}

func TestValidateProbeTraceRejectsLegacySingleQueryEvidence(t *testing.T) {
	records, err := trace.DecodeNDJSON(bytes.NewReader(validTraceData(t)))
	if err != nil {
		t.Fatal(err)
	}
	evidence := validIdentityEvidence()
	evidence.Queries[0].Steps = nil
	document, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	records[len(records)-1].Semantic.Data = document
	p, err := deviceprofile.Decode(strings.NewReader(validProfileDocument))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateProbeTrace(records, p, "usb-midi"); err == nil || !strings.Contains(err.Error(), "structured causal step evidence") {
		t.Fatalf("validateProbeTrace error = %v", err)
	}
}

func TestValidateProbeTraceVerifiesIdentityPinnedCompoundRead(t *testing.T) {
	profile, err := deviceprofile.LoadFile("../examples/devices/yamaha.montage-m.json")
	if err != nil {
		t.Fatal(err)
	}
	valid := func() []trace.Record {
		identity, _ := yamaham.EncodeIdentityReply(yamaham.IdentityReply{Model: yamaham.MontageM6, VersionOffsetTenths: 21})
		name := append([]byte{0xf0, 0x43, 0x10, 0x7f, 0x1c, 0x0d, 0x06, 0x00, 0x00, 0x00}, []byte("Dave Performance    ")...)
		name = append(name, 0xf7)
		evidence := probe.Evidence{Outcome: "complete", ObservedFrames: 2, Queries: []probe.QueryEvidence{{
			ID: catalog.MontageMCurrentPerformanceName, Matched: true, ResponseSequence: 5,
			Steps: []probe.StepEvidence{
				{ID: catalog.MontageMIdentityQuery, RequestSequence: 2, AcceptedResponseSequences: []uint64{3}, Complete: true},
				{ID: "montage-m.performance-name.step", RequestSequence: 4, PriorInboundSequence: 1, AcceptedResponseSequences: []uint64{5}, Complete: true},
			},
		}}}
		document, _ := json.Marshal(evidence)
		return []trace.Record{
			{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 1, Semantic: &trace.Semantic{Kind: "probe.started", Data: []byte(`{"endpoints":["endpoint-1"],"queries":["montage-m.current-performance-name"]}`)}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, Metadata: map[string]string{"endpoint": "endpoint-1", "queryID": catalog.MontageMCurrentPerformanceName, "stepID": catalog.MontageMIdentityQuery, "stepIndex": "0", "priorInboundSequence": "0"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.HostToDevice, Data: yamaham.IdentityRequest()}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 3, Metadata: map[string]string{"endpoint": "endpoint-1", "transportSequence": "1"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.DeviceToHost, Data: identity}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 4, Metadata: map[string]string{"endpoint": "endpoint-1", "queryID": catalog.MontageMCurrentPerformanceName, "stepID": "montage-m.performance-name.step", "stepIndex": "1", "priorInboundSequence": "1"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.HostToDevice, Data: []byte{0xf0, 0x43, 0x30, 0x7f, 0x1c, 0x0d, 0x06, 0x00, 0x00, 0x00, 0xf7}}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 5, Metadata: map[string]string{"endpoint": "endpoint-1", "transportSequence": "2"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.DeviceToHost, Data: name}},
			{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 6, Semantic: &trace.Semantic{Kind: "probe.evidence", Data: document}},
		}
	}
	if _, err := validateProbeTrace(valid(), profile, "coremidi"); err != nil {
		t.Fatalf("valid compound trace: %v", err)
	}
	tests := []struct {
		name   string
		mutate func([]trace.Record)
	}{
		{"wrong second request", func(records []trace.Record) { records[3].Raw.Data[6] = 0x07 }},
		{"wrong response endpoint", func(records []trace.Record) { records[4].Metadata["endpoint"] = "endpoint-2" }},
		{"stale response", func(records []trace.Record) { records[4].Metadata["transportSequence"] = "1" }},
		{"wrong step metadata", func(records []trace.Record) { records[3].Metadata["stepIndex"] = "0" }},
		{"missing transport sequence", func(records []trace.Record) { delete(records[4].Metadata, "transportSequence") }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			records := valid()
			test.mutate(records)
			if _, err := validateProbeTrace(records, profile, "coremidi"); err == nil {
				t.Fatal("tampered compound trace was accepted")
			}
		})
	}
}

func TestValidateProbeTracePreservesRejectedYamahaIdentity(t *testing.T) {
	p, err := deviceprofile.LoadFile("../examples/devices/yamaha.montage-m.json")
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
	records := []trace.Record{
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 1, Semantic: &trace.Semantic{Kind: "probe.started", Data: []byte(`{"endpoints":["endpoint-1"],"queries":["montage-m.current-performance-name"]}`)}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, Metadata: map[string]string{"endpoint": "endpoint-1", "queryID": catalog.MontageMCurrentPerformanceName, "stepID": catalog.MontageMIdentityQuery, "stepIndex": "0", "priorInboundSequence": "0"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.HostToDevice, Data: yamaham.IdentityRequest()}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 3, Metadata: map[string]string{"endpoint": "endpoint-1", "transportSequence": "1"}, Raw: &trace.RawFrame{Transport: "coremidi", Direction: trace.DeviceToHost, Data: wrongFamily}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 4, Semantic: &trace.Semantic{Kind: "probe.query-step-ended", Data: []byte(`{"queryID":"montage-m.current-performance-name","stepID":"montage-m.identity","stepIndex":0,"outcome":"response"}`)}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 5, Semantic: &trace.Semantic{Kind: "probe.evidence", Data: document}},
	}
	if _, err := validateProbeTrace(records, p, "coremidi"); err != nil {
		t.Fatalf("rejected response evidence was not preservable: %v", err)
	}
	evidence.Queries[0].Steps[0].RejectedResponseSequence = 0
	document, _ = json.Marshal(evidence)
	records[len(records)-1].Semantic.Data = document
	if _, err := validateProbeTrace(records, p, "coremidi"); err == nil {
		t.Fatal("response outcome without rejected-frame evidence was accepted")
	}
}

func TestVerifyDirBindsDeviceIdentityAndEvidenceReport(t *testing.T) {
	t.Run("device identity", func(t *testing.T) {
		dir := t.TempDir()
		data := validTraceData(t)
		manifest := validManifest(data)
		manifest.Device.Manufacturer = "Yamaha"
		manifest.Device.Model = "MOTIF XF"
		writeBundleFixture(t, dir, data, manifest)
		if _, err := VerifyDir(dir); err == nil || !strings.Contains(err.Error(), "does not match profile") {
			t.Fatalf("VerifyDir error = %v", err)
		}
	})

	t.Run("report differs from trace", func(t *testing.T) {
		dir := t.TempDir()
		data := validTraceData(t)
		manifest := validManifest(data)
		tampered, err := json.Marshal(probe.Evidence{
			Outcome: "complete", ObservedFrames: 999,
			Queries: []probe.QueryEvidence{{ID: "take5.identity", Matched: true, ResponseSequence: 3}},
		})
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(tampered)
		manifest.Artifacts[2].SHA256 = hex.EncodeToString(digest[:])
		manifest.Artifacts[2].Bytes = int64(len(tampered))
		writeBundleFixture(t, dir, data, manifest)
		if err := os.WriteFile(filepath.Join(dir, "evidence.json"), tampered, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyDir(dir); err == nil || !strings.Contains(err.Error(), "does not match terminal trace") {
			t.Fatalf("VerifyDir error = %v", err)
		}
	})
}

func TestVerifyDirRejectsSymlinkBundleRoot(t *testing.T) {
	realDirectory := t.TempDir()
	data := validTraceData(t)
	writeBundleFixture(t, realDirectory, data, validManifest(data))
	link := filepath.Join(t.TempDir(), "bundle-link")
	if err := os.Symlink(realDirectory, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := VerifyDir(link); err == nil || !strings.Contains(err.Error(), "bundle root") {
		t.Fatalf("VerifyDir error = %v", err)
	}
}

const validProfileDocument = `{
  "schema":"urn:dave:device-profile:v0alpha1",
	"id":"sequential.take-5",
	"manufacturer":"Sequential",
	"model":"Take 5",
  "coverage":{"level":"partial","confidence":"spec-validated","sources":[{"title":"manual","url":"https://example.com/manual.pdf","kind":"manufacturer"}]},
  "transports":[{"id":"usb-midi","kind":"midi1","direction":"duplex"}],
  "stateScopes":[{"id":"device.identity","class":"runtime","authority":"device-owned","operations":["query"]}],
	"actions":[{"id":"device.identity.request","scope":"device.identity","operations":["query"],"binding":{"transport":"usb-midi","protocol":"sequential-take5-sysex","address":{"operation":"identity-request"}}}]
}`

func validTraceData(t *testing.T) []byte {
	t.Helper()
	evidence, err := json.Marshal(validIdentityEvidence())
	if err != nil {
		t.Fatal(err)
	}
	response, err := take5.EncodeIdentityReply(take5.IdentityReply{DeviceID: 1, OSHigh: 2, OSMiddle: 0, OSLow: 0})
	if err != nil {
		t.Fatal(err)
	}
	records := []trace.Record{
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 1, Semantic: &trace.Semantic{Kind: "probe.started", Data: []byte(`{"endpoints":["test"],"queries":["take5.identity"]}`)}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, Metadata: map[string]string{"endpoint": "test", "queryID": "take5.identity", "stepID": "take5.identity", "stepIndex": "0", "priorInboundSequence": "0"}, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.HostToDevice, Data: []byte{0xf0, 0x7e, 0x7f, 0x06, 0x01, 0xf7}}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 3, Metadata: map[string]string{"endpoint": "test", "transportSequence": "1"}, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: response}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: 4, Semantic: &trace.Semantic{Kind: "probe.evidence", Data: evidence}},
	}
	var document bytes.Buffer
	if err := trace.EncodeNDJSON(&document, records); err != nil {
		t.Fatal(err)
	}
	return document.Bytes()
}

func validEvidenceReportData() []byte {
	document, err := json.Marshal(validIdentityEvidence())
	if err != nil {
		panic(err)
	}
	return document
}

func validIdentityEvidence() probe.Evidence {
	return probe.Evidence{
		Outcome: "complete", ObservedFrames: 1,
		Queries: []probe.QueryEvidence{{
			ID: "take5.identity", Matched: true, ResponseSequence: 3,
			Steps: []probe.StepEvidence{{ID: "take5.identity", RequestSequence: 2, AcceptedResponseSequences: []uint64{3}, Complete: true}},
		}},
	}
}

func writeBundleFixture(t *testing.T, dir string, traceData []byte, manifest Manifest) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "traces"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traces", "identity.ndjson"), traceData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device-profile.json"), []byte(validProfileDocument), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "evidence.json"), validEvidenceReportData(), 0o600); err != nil {
		t.Fatal(err)
	}
	document, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename), document, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsDuplicateAndUnknownKeys(t *testing.T) {
	duplicate := `{"schema":"urn:dave:conformance:v0alpha1","schema":"urn:dave:conformance:v0alpha1"}`
	if _, err := Load(strings.NewReader(duplicate)); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate error = %v", err)
	}
	document, err := json.Marshal(validManifest([]byte("trace\n")))
	if err != nil {
		t.Fatal(err)
	}
	document = append(document[:len(document)-1], []byte(`,"surprise":true}`)...)
	if _, err := Load(bytes.NewReader(document)); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown field error = %v", err)
	}
}

func TestVerifyDirRejectsDigestMismatch(t *testing.T) {
	dir := t.TempDir()
	data := []byte("trace\n")
	manifest := validManifest(data)
	if err := os.Mkdir(filepath.Join(dir, "traces"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traces", "identity.ndjson"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest.Artifacts[0].Bytes = int64(len("other\n"))
	document, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename), document, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyDir(dir); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("VerifyDir error = %v", err)
	}
}

func TestVerifyDirRejectsSymlinkedParent(t *testing.T) {
	bundle := t.TempDir()
	outside := t.TempDir()
	data := []byte("trace\n")
	manifest := validManifest(data)
	manifest.Artifacts[0].Path = "linked/identity.ndjson"
	manifest.Cases[0].Evidence[0] = manifest.Artifacts[0].Path
	if err := os.WriteFile(filepath.Join(outside, "identity.ndjson"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(bundle, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	document, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, ManifestFilename), document, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyDir(bundle); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("VerifyDir error = %v", err)
	}
}

func TestManifestTextAndCollectionBounds(t *testing.T) {
	tests := map[string]func(*Manifest){
		"profile id":  func(m *Manifest) { m.Profile.ID = strings.Repeat("x", maxTextCharacters+1) },
		"case detail": func(m *Manifest) { m.Cases[0].Detail = strings.Repeat("x", maxTextCharacters+1) },
		"redactions": func(m *Manifest) {
			m.Redactions = make([]string, maxItems+1)
			for i := range m.Redactions {
				m.Redactions[i] = "x"
			}
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			manifest := validManifest([]byte("trace\n"))
			mutate(&manifest)
			if err := manifest.Validate(); err == nil {
				t.Fatal("Validate succeeded")
			}
		})
	}
}

func TestManifestContractCorpus(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	compiler.UseRegexpEngine(compileECMAScriptRegexp)
	schema, err := compiler.Compile("../schema/conformance-manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name        string
		mutate      func(*Manifest)
		schemaValid bool
		goValid     bool
	}{
		{name: "valid baseline", schemaValid: true, goValid: true},
		{name: "terminal control is shape-invalid", mutate: func(m *Manifest) { m.Device.Manufacturer = "ACME\nFORGED" }, schemaValid: false, goValid: false},
		{name: "profile artifact is required", mutate: func(m *Manifest) { m.Artifacts = m.Artifacts[:1] }, schemaValid: false, goValid: false},
		{name: "trace artifact is required", mutate: func(m *Manifest) { m.Artifacts = m.Artifacts[1:] }, schemaValid: false, goValid: false},
		{name: "report artifact is required", mutate: func(m *Manifest) { m.Artifacts = m.Artifacts[:2] }, schemaValid: false, goValid: false},
		{name: "report media type is fixed", mutate: func(m *Manifest) { m.Artifacts[2].MediaType = "application/json" }, schemaValid: false, goValid: false},
		{name: "mutating operation is shape-invalid", mutate: func(m *Manifest) { m.Cases[0].Operation = "factory-reset" }, schemaValid: false, goValid: false},
		{name: "profile digest binding is semantic", mutate: func(m *Manifest) { m.Profile.SHA256 = strings.Repeat("2", 64) }, schemaValid: true, goValid: false},
		{name: "duplicate case id is semantic", mutate: func(m *Manifest) { m.Cases = append(m.Cases, m.Cases[0]) }, schemaValid: true, goValid: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := validManifest([]byte("trace\n"))
			if test.mutate != nil {
				test.mutate(&manifest)
			}
			document, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(document))
			if err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(instance); (err == nil) != test.schemaValid {
				t.Fatalf("JSON Schema valid = %t, want %t: %v", err == nil, test.schemaValid, err)
			}
			if err := manifest.Validate(); (err == nil) != test.goValid {
				t.Fatalf("Go Validate valid = %t, want %t: %v", err == nil, test.goValid, err)
			}
		})
	}
}

type ecmaRegexp regexp2.Regexp

func (regexp *ecmaRegexp) MatchString(value string) bool {
	matched, err := (*regexp2.Regexp)(regexp).MatchString(value)
	return err == nil && matched
}

func (regexp *ecmaRegexp) String() string {
	return (*regexp2.Regexp)(regexp).String()
}

func compileECMAScriptRegexp(expression string) (jsonschema.Regexp, error) {
	compiled, err := regexp2.Compile(expression, regexp2.ECMAScript)
	if err != nil {
		return nil, err
	}
	return (*ecmaRegexp)(compiled), nil
}
