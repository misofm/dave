package catalog

import (
	"bytes"
	"testing"

	"github.com/misofm/dave/device/circuittracks"
	"github.com/misofm/dave/device/take5"
	"github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/transport"
)

const endpoint transport.Endpoint = "device-1"

func TestCircuitTracksCurrentPatchQuery(t *testing.T) {
	query, err := CircuitTracksCurrentPatch(endpoint, circuittracks.Synth2)
	if err != nil {
		t.Fatal(err)
	}
	request := query.Bytes()
	request[7] = 0
	if query.Bytes()[7] != 1 {
		t.Fatal("query bytes alias caller output")
	}
	patch := make([]byte, circuittracks.PatchSize)
	response, _ := circuittracks.EncodeReplaceCurrentPatch(circuittracks.Synth2, patch)
	if err := query.Match(transport.Frame{Endpoint: endpoint, Data: response}); err != nil {
		t.Fatal(err)
	}
	wrong, _ := circuittracks.EncodeReplaceCurrentPatch(circuittracks.Synth1, patch)
	if err := query.Match(transport.Frame{Endpoint: endpoint, Data: wrong}); err == nil {
		t.Fatal("wrong synth part matched")
	}
}

func TestRegisteredForProfileRequiresCompiledAction(t *testing.T) {
	document := []byte(`{
		"schema":"urn:dave:device-profile:v0alpha1",
		"id":"sequential.take-5","manufacturer":"Sequential","model":"Take 5",
		"coverage":{"level":"partial","confidence":"spec-validated","sources":[{"title":"manual","url":"https://example.com/manual.pdf","kind":"manufacturer"}]},
		"transports":[{"id":"usb-midi","kind":"midi1","direction":"duplex"}],
		"stateScopes":[{"id":"device.identity","class":"runtime","authority":"device-owned","operations":["query"]}],
		"actions":[{"id":"device.identity.request","scope":"device.identity","operations":["query"],"binding":{"transport":"usb-midi","protocol":"sequential-take5-sysex","address":{"operation":"identity-request"}}}]
	}`)
	parsed, err := profile.Decode(bytes.NewReader(document))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RegisteredForProfile(parsed, Take5IdentityQuery, endpoint); err != nil {
		t.Fatal(err)
	}
	actions := parsed.Actions
	parsed.Actions = nil
	if _, err := RegisteredForProfile(parsed, Take5IdentityQuery, endpoint); err == nil {
		t.Fatal("profile without the registered action was accepted")
	}
	parsed.Actions = actions
	parsed.Transports[0].Direction = "input"
	if _, err := RegisteredForProfile(parsed, Take5IdentityQuery, endpoint); err == nil {
		t.Fatal("input-only profile transport was accepted")
	}
}

func TestTake5Queries(t *testing.T) {
	identity, err := Take5Identity(endpoint, 0x7f)
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := take5.EncodeIdentityReply(take5.IdentityReply{DeviceID: 3, OSHigh: 1, OSMiddle: 2, OSLow: 3})
	if err := identity.Match(transport.Frame{Endpoint: endpoint, Data: reply}); err != nil {
		t.Fatalf("broadcast identity: %v", err)
	}
	directed, _ := Take5Identity(endpoint, 2)
	if err := directed.Match(transport.Frame{Endpoint: endpoint, Data: reply}); err == nil {
		t.Fatal("wrong directed device ID matched")
	}

	edit, err := Take5EditBuffer(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	packed := make([]byte, take5.PackedDataSize)
	dump, _ := take5.EncodeEditBufferDataDump(packed)
	if err := edit.Match(transport.Frame{Endpoint: endpoint, Data: dump}); err != nil {
		t.Fatal(err)
	}
	program, _ := take5.EncodeProgramDataDump(take5.ProgramDumpAddress{Bank: 0, Program: 1}, packed)
	if err := edit.Match(transport.Frame{Endpoint: endpoint, Data: program}); err == nil {
		t.Fatal("program dump matched edit-buffer query")
	}
}

func TestYamahaMQueries(t *testing.T) {
	identity, err := YamahaMIdentity(endpoint, yamaham.FamilyMontageM)
	if err != nil {
		t.Fatal(err)
	}
	montageReply, _ := yamaham.EncodeIdentityReply(yamaham.IdentityReply{Model: yamaham.MontageM8X, VersionOffsetTenths: 21})
	if err := identity.Match(transport.Frame{Endpoint: endpoint, Data: montageReply}); err != nil {
		t.Fatal(err)
	}
	modxReply, _ := yamaham.EncodeIdentityReply(yamaham.IdentityReply{Model: yamaham.MODXM8, VersionOffsetTenths: 10})
	if err := identity.Match(transport.Frame{Endpoint: endpoint, Data: modxReply}); err == nil {
		t.Fatal("wrong Yamaha family matched identity query")
	}
	collector, err := identity.NewResponseCollector()
	if err != nil {
		t.Fatal(err)
	}
	if accepted, complete, err := collector.Consume(transport.Frame{Endpoint: endpoint, Data: []byte{0xfe}}); err != nil || accepted || complete {
		t.Fatalf("ambient frame = %t, %t, %v", accepted, complete, err)
	}
	if accepted, complete, err := collector.Consume(transport.Frame{Endpoint: endpoint, Data: modxReply}); err == nil || accepted || complete {
		t.Fatalf("wrong-family frame = %t, %t, %v", accepted, complete, err)
	}

	if _, err := YamahaMIdentity(endpoint, yamaham.Family("unknown")); err == nil {
		t.Fatal("unknown Yamaha family accepted")
	}
}

func TestYamahaRegisteredQueriesAreBoundToProfiles(t *testing.T) {
	tests := []struct {
		path    string
		queries []string
	}{
		{"../../examples/devices/yamaha.montage-m.json", []string{MontageMIdentityQuery}},
		{"../../examples/devices/yamaha.modx-m.json", []string{MODXMIdentityQuery}},
	}
	for _, test := range tests {
		p, err := profile.LoadFile(test.path)
		if err != nil {
			t.Fatal(err)
		}
		for _, queryID := range test.queries {
			query, err := RegisteredForProfile(p, queryID, endpoint)
			if err != nil || query.ID() != queryID || !query.AdapterValidated() {
				t.Fatalf("RegisteredForProfile(%s, %s) = %#v, %v", p.ID, queryID, query, err)
			}
		}
	}
	if _, err := Registered("yamaha.montage-m", MODXMIdentityQuery, endpoint); err == nil {
		t.Fatal("cross-family Yamaha query was registered")
	}
	for _, test := range []struct {
		profileID string
		queryID   string
	}{
		{"yamaha.montage-m", "montage-m.performance-name"},
		{"yamaha.modx-m", "modx-m.performance-name"},
	} {
		if _, err := Registered(test.profileID, test.queryID, endpoint); err == nil {
			t.Fatalf("family-unverifiable physical query %q was registered", test.queryID)
		}
	}
}

func TestYamahaCurrentPerformanceNameIsIdentityPinnedCompoundRead(t *testing.T) {
	tests := []struct {
		profilePath string
		queryID     string
		family      yamaham.Family
		model       yamaham.Model
	}{
		{"../../examples/devices/yamaha.montage-m.json", MontageMCurrentPerformanceName, yamaham.FamilyMontageM, yamaham.MontageM6},
		{"../../examples/devices/yamaha.modx-m.json", MODXMCurrentPerformanceName, yamaham.FamilyMODXM, yamaham.MODXM6},
	}
	for _, test := range tests {
		t.Run(test.queryID, func(t *testing.T) {
			p, err := profile.LoadFile(test.profilePath)
			if err != nil {
				t.Fatal(err)
			}
			read, err := RegisteredReadForProfile(p, test.queryID, endpoint)
			if err != nil {
				t.Fatal(err)
			}
			compound, ok := read.Compound()
			if !ok || compound.ID() != test.queryID || compound.Endpoint() != endpoint {
				t.Fatalf("read = %#v", read)
			}
			steps := compound.Steps()
			if len(steps) != 2 || steps[0].ID() == steps[1].ID() {
				t.Fatalf("compound steps = %#v", steps)
			}
			identity, _ := yamaham.EncodeIdentityReply(yamaham.IdentityReply{Model: test.model})
			if err := steps[0].Match(transport.Frame{Endpoint: endpoint, Data: identity}); err != nil {
				t.Fatalf("identity step: %v", err)
			}
			name := append([]byte{0xf0, 0x43, 0x10, 0x7f, 0x1c, 0x0d, 0x06, 0x00, 0x00, 0x00}, []byte("Dave Performance    ")...)
			name = append(name, 0xf7)
			if err := steps[1].Match(transport.Frame{Endpoint: endpoint, Data: name}); err != nil {
				t.Fatalf("name step: %v", err)
			}
			collector, err := steps[1].NewResponseCollector()
			if err != nil {
				t.Fatal(err)
			}
			malformed := append([]byte(nil), name...)
			malformed[len(malformed)-2] = 0x1f
			if accepted, complete, err := collector.Consume(transport.Frame{Endpoint: endpoint, Data: malformed}); err == nil || accepted || complete {
				t.Fatalf("malformed name = %t, %t, %v", accepted, complete, err)
			}

			actions := p.Actions
			p.Actions = actions[:1]
			if _, err := RegisteredReadForProfile(p, test.queryID, endpoint); err == nil {
				t.Fatal("profile without Performance-name action was accepted")
			}
		})
	}
	if _, err := RegisteredRead("yamaha.montage-m", MODXMCurrentPerformanceName, endpoint); err == nil {
		t.Fatal("cross-family compound query was registered")
	}
}

func TestYamahaCurrentPerformanceBulkIsBoundedCollectingCompoundRead(t *testing.T) {
	tests := []struct {
		profilePath string
		queryID     string
	}{
		{"../../examples/devices/yamaha.montage-m.json", MontageMCurrentPerformanceBulk},
		{"../../examples/devices/yamaha.modx-m.json", MODXMCurrentPerformanceBulk},
	}
	header := []byte{0xf0, 0x43, 0x00, 0x7f, 0x1c, 0x00, 0x05, 0x0d, 0x04, 0x04, 0x00, 0x00, 0x6b, 0xf7}
	footer := []byte{0xf0, 0x43, 0x00, 0x7f, 0x1c, 0x00, 0x05, 0x0d, 0x05, 0x04, 0x00, 0x00, 0x6a, 0xf7}
	for _, test := range tests {
		t.Run(test.queryID, func(t *testing.T) {
			p, err := profile.LoadFile(test.profilePath)
			if err != nil {
				t.Fatal(err)
			}
			read, err := RegisteredReadForProfile(p, test.queryID, endpoint)
			if err != nil {
				t.Fatal(err)
			}
			compound, ok := read.Compound()
			if !ok || len(compound.Steps()) != 2 {
				t.Fatalf("read = %#v", read)
			}
			bulk := compound.Steps()[1]
			collector, err := bulk.NewResponseCollector()
			if err != nil {
				t.Fatal(err)
			}
			if accepted, complete, err := collector.Consume(transport.Frame{Endpoint: endpoint, Data: []byte{0xfe}}); err != nil || accepted || complete {
				t.Fatalf("ambient = %t, %t, %v", accepted, complete, err)
			}
			if accepted, complete, err := collector.Consume(transport.Frame{Endpoint: endpoint, Data: header}); err != nil || !accepted || complete {
				t.Fatalf("header = %t, %t, %v", accepted, complete, err)
			}
			if accepted, complete, err := collector.Consume(transport.Frame{Endpoint: endpoint, Data: footer}); err != nil || !accepted || !complete {
				t.Fatalf("footer = %t, %t, %v", accepted, complete, err)
			}
		})
	}
	if _, err := RegisteredRead("yamaha.montage-m", MODXMCurrentPerformanceBulk, endpoint); err == nil {
		t.Fatal("cross-family bulk query was registered")
	}
}

func TestRegisteredCatalogBindsProfileAndQueryID(t *testing.T) {
	tests := []struct {
		profile string
		query   string
	}{
		{"novation.circuit-tracks", CircuitTracksCurrentPatchSynth1},
		{"novation.circuit-tracks", CircuitTracksCurrentPatchSynth2},
		{"sequential.take-5", Take5IdentityQuery},
		{"sequential.take-5", Take5EditBufferQuery},
		{"yamaha.montage-m", MontageMIdentityQuery},
		{"yamaha.modx-m", MODXMIdentityQuery},
		{"yamaha.montage-m", MontageMCurrentPerformanceBulk},
		{"yamaha.modx-m", MODXMCurrentPerformanceBulk},
	}
	for _, test := range tests {
		read, err := RegisteredRead(test.profile, test.query, endpoint)
		if err != nil || read.ID() != test.query || len(read.Steps()) == 0 {
			t.Fatalf("RegisteredRead(%q, %q) = %#v, %v", test.profile, test.query, read, err)
		}
	}
	if _, err := RegisteredRead("sequential.take-5", CircuitTracksCurrentPatchSynth1, endpoint); err == nil {
		t.Fatal("cross-profile query was registered")
	}
}
