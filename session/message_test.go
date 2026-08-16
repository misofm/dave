package session

import (
	"strings"
	"testing"

	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/runtime"
)

func TestRequestEnvelope(t *testing.T) {
	request := NewRequest(runtime.Request{Device: "example.synth", Operation: profile.SetVolatile, Target: "filter.cutoff"})
	if err := request.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	decoded, err := DecodeRequest(strings.NewReader(`{"schema":"urn:dave:session:v0alpha1","type":"request","request":{"device":"example.synth","operation":"set-volatile","target":"filter.cutoff"}}`))
	if err != nil {
		t.Fatalf("DecodeRequest() error = %v", err)
	}
	if decoded.Request.Target != "filter.cutoff" {
		t.Fatalf("target = %q", decoded.Request.Target)
	}
}

func TestRequestEnvelopeRejectsInvalidContract(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"wrong type", `{"schema":"urn:dave:session:v0alpha1","type":"event","request":{"device":"example.synth","operation":"query","target":"patch.read"}}`, "type"},
		{"missing semantic target", `{"schema":"urn:dave:session:v0alpha1","type":"request","request":{"device":"example.synth","operation":"query"}}`, "required"},
		{"unknown field", `{"schema":"urn:dave:session:v0alpha1","type":"request","request":{"device":"example.synth","operation":"query","target":"patch.read"},"surprise":true}`, "unknown field"},
		{"malformed payload", `{"schema":"urn:dave:session:v0alpha1","type":"request","request":{"device":"example.synth","operation":"query","target":"patch.read","payload":{"broken":}}}`, "invalid character"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeRequest(strings.NewReader(tt.body))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("DecodeRequest() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestResponseRequiresExactlyOneOutcome(t *testing.T) {
	base := Response{
		Schema: SchemaV0Alpha1, Type: ResponseType, ID: "request-1", Device: "example.synth", Phase: "planned",
		Verification: Verification{Method: "none", Confidence: "unverified"},
	}
	tests := []struct {
		name string
		edit func(*Response)
		want string
	}{
		{"result", func(r *Response) { r.Result = []byte(`{"ok":true}`) }, ""},
		{"error", func(r *Response) { r.Error = &Error{Code: "bad-request", Message: "invalid target"} }, ""},
		{"neither", func(r *Response) {}, "exactly one"},
		{"both", func(r *Response) {
			r.Result = []byte(`null`)
			r.Error = &Error{Code: "bad-request", Message: "invalid target"}
		}, "exactly one"},
		{"invalid result json", func(r *Response) { r.Result = []byte(`{`) }, "valid JSON"},
		{"invalid error", func(r *Response) { r.Error = &Error{Code: "bad-request"} }, "error code and message"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := base
			tt.edit(&got)
			err := got.Validate()
			if tt.want == "" && err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("Validate() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestEventValidation(t *testing.T) {
	event := Event{Schema: SchemaV0Alpha1, Type: EventType, Device: "example.synth", Kind: "state.changed", Data: []byte(`{"target":"filter.cutoff"}`)}
	if err := event.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	event.Data = []byte(`{`)
	if err := event.Validate(); err == nil || !strings.Contains(err.Error(), "valid JSON") {
		t.Fatalf("Validate() error = %v, want invalid data", err)
	}
}
