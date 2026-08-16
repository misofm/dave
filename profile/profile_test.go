package profile

import (
	"bytes"
	"strings"
	"testing"
)

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"schema":"urn:dave:device-profile:v0alpha1"}`))
	f.Add([]byte(`{"id":"a","id":"b"}`))
	f.Fuzz(func(t *testing.T, document []byte) {
		_, _ = Decode(bytes.NewReader(document))
	})
}

func TestDecodeMinimalProfile(t *testing.T) {
	const document = `{
  "schema": "urn:dave:device-profile:v0alpha1",
  "id": "example.synth",
  "manufacturer": "Example",
  "model": "Synth",
  "coverage": {
    "level": "partial",
    "confidence": "spec-validated",
    "sources": [{"title":"Manual", "url":"https://example.com/manual", "kind":"manufacturer"}]
  },
  "transports": [{"id":"usb-midi", "kind":"midi1", "direction":"duplex"}],
  "stateScopes": [{
    "id":"patch.edit-buffer",
    "class":"edit-buffer",
    "authority":"device-owned",
    "operations":["query", "set-volatile", "verify"]
  }],
  "properties": [{
    "id":"filter.cutoff",
    "scope":"patch.edit-buffer",
    "value":{"type":"integer", "minimum":0, "maximum":127},
    "operations":["set-volatile"],
    "binding":{"transport":"usb-midi", "protocol":"cc", "address":{"cc":74}}
  }]
}`

	p, err := Decode(strings.NewReader(document))
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if p.ID != "example.synth" {
		t.Fatalf("ID = %q, want example.synth", p.ID)
	}
}

func TestDecodeRejectsOperationNotSupportedByScope(t *testing.T) {
	const document = `{
  "schema": "urn:dave:device-profile:v0alpha1",
  "id": "example.synth",
  "manufacturer": "Example",
  "model": "Synth",
  "coverage": {
    "level": "partial",
    "confidence": "spec-validated",
    "sources": [{"title":"Manual", "url":"https://example.com/manual", "kind":"manufacturer"}]
  },
  "transports": [{"id":"usb-midi", "kind":"midi1", "direction":"duplex"}],
  "stateScopes": [{
    "id":"patch.edit-buffer",
    "class":"edit-buffer",
    "authority":"device-owned",
    "operations":["query"]
  }],
  "properties": [{
    "id":"filter.cutoff",
    "scope":"patch.edit-buffer",
    "value":{"type":"integer"},
    "operations":["write-persistent"],
    "binding":{"transport":"usb-midi", "protocol":"cc"}
  }]
}`

	_, err := Decode(strings.NewReader(document))
	if err == nil || !strings.Contains(err.Error(), "not supported by scope") {
		t.Fatalf("Decode() error = %v, want unsupported operation", err)
	}
}

func TestDecodeRejectsUnknownFields(t *testing.T) {
	const document = `{"schema":"urn:dave:device-profile:v0alpha1","surprise":true}`
	_, err := Decode(strings.NewReader(document))
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("Decode() error = %v, want unknown field", err)
	}
}

func TestDecodeRejectsDuplicateKeys(t *testing.T) {
	_, err := Decode(strings.NewReader(`{"schema":"urn:dave:device-profile:v0alpha1","schema":"urn:dave:device-profile:v0alpha1"}`))
	if err == nil || !strings.Contains(err.Error(), "duplicate object key") {
		t.Fatalf("Decode() error = %v, want duplicate key error", err)
	}
}

func TestValidateRejectsUnsafeConstraintReferences(t *testing.T) {
	tests := []struct {
		name       string
		constraint Constraint
		want       string
	}{
		{
			name:       "unknown constraint kind",
			constraint: Constraint{Kind: "destrutive", AppliesTo: []string{"filter.cutoff"}, Description: "typo must fail closed"},
			want:       "unknown constraint kind",
		},
		{
			name:       "unknown target",
			constraint: Constraint{Kind: "destructive", AppliesTo: []string{"target:missing"}, Description: "stale target must fail"},
			want:       "unknown target",
		},
		{
			name:       "ambiguous legacy reference",
			constraint: Constraint{Kind: "destructive", AppliesTo: []string{"filter.cutoff"}, Description: "ambiguous must be explicit"},
			want:       "ambiguous reference",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validationProfile()
			if tt.name == "ambiguous legacy reference" {
				p.StateScopes[0].ID = "filter.cutoff"
				p.Properties[0].Scope = "filter.cutoff"
				p.Actions[0].Scope = "filter.cutoff"
				p.Events[0].Scope = "filter.cutoff"
			}
			p.Constraints = []Constraint{tt.constraint}
			err := p.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestValidateVerificationEvidence(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Profile)
		want   string
	}{
		{
			name: "readback requires queryable target",
			mutate: func(p *Profile) {
				p.Properties[0].Verification = &Verification{Method: "readback", Target: "target:filter.cutoff", Correlation: "payload-match", Description: "read the value back"}
			},
			want: "must support query or observe",
		},
		{
			name: "acknowledgement event must be input capable",
			mutate: func(p *Profile) {
				p.Transports[0].Direction = "output"
			},
			want: "output-only transport",
		},
		{
			name: "unknown evidence event",
			mutate: func(p *Profile) {
				p.Properties[0].Verification = &Verification{Method: "echo", Target: "event:missing", Description: "echo"}
			},
			want: "unknown event",
		},
		{
			name: "acknowledgement requires correlation",
			mutate: func(p *Profile) {
				p.Properties[0].Verification.Correlation = ""
			},
			want: "requires correlation",
		},
		{
			name: "correlation strategy is constrained",
			mutate: func(p *Profile) {
				p.Properties[0].Verification.Correlation = "whatever-arrived-last"
			},
			want: "unknown verification correlation",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validationProfile()
			tt.mutate(&p)
			err := p.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestValidateRejectsDuplicateTargetAndInvalidEnum(t *testing.T) {
	p := validationProfile()
	p.Actions = append(p.Actions, Action{ID: "filter.cutoff", Scope: "patch.edit", Operations: []Operation{Query}, Binding: Binding{Transport: "usb-midi", Protocol: "sysex"}})
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate target") {
		t.Fatalf("Validate() error = %v, want duplicate target", err)
	}

	p = validationProfile()
	p.Properties[0].Value = ValueSchema{Type: "enum", Enum: []EnumValue{{Value: 1, Label: "One"}, {Value: 1, Label: "Again"}}}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate enum value") {
		t.Fatalf("Validate() error = %v, want duplicate enum value", err)
	}
}

func TestDecodeRejectsOversizedDocument(t *testing.T) {
	_, err := Decode(strings.NewReader(strings.Repeat(" ", MaxDocumentBytes+1)))
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("Decode() error = %v, want maximum size error", err)
	}
}

func validationProfile() Profile {
	return Profile{
		Schema:       SchemaV0Alpha1,
		ID:           "example.synth",
		Manufacturer: "Example",
		Model:        "Synth",
		Coverage:     Coverage{Level: "partial", Confidence: "spec-validated", Sources: []Source{{Title: "Manual", URL: "https://example.test/manual", Kind: "manufacturer"}}},
		Transports:   []Transport{{ID: "usb-midi", Kind: "midi1", Direction: "duplex"}},
		StateScopes:  []StateScope{{ID: "patch.edit", Class: "edit-buffer", Authority: "device-owned", Operations: []Operation{Query, SetVolatile}}},
		Properties: []Property{{
			ID: "filter.cutoff", Scope: "patch.edit", Value: ValueSchema{Type: "integer"}, Operations: []Operation{SetVolatile}, Binding: Binding{Transport: "usb-midi", Protocol: "midi-cc"},
			Verification: &Verification{Method: "device-acknowledgement", Target: "event:write-ack", Correlation: "request-id", Description: "acknowledge write"},
		}},
		Actions: []Action{{ID: "patch.request-current", Scope: "patch.edit", Operations: []Operation{Query}, Binding: Binding{Transport: "usb-midi", Protocol: "sysex"}}},
		Events:  []Event{{ID: "write-ack", Scope: "patch.edit", Binding: Binding{Transport: "usb-midi", Protocol: "sysex"}}},
	}
}
