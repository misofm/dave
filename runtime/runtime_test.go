package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/misofm/dave/profile"
)

func TestPlannerPlan(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*profile.Profile)
		request   Request
		wantCode  string
		checkPlan func(*testing.T, Plan)
	}{
		{
			name:    "plans volatile property with available verification",
			request: Request{ID: "r-1", Device: "example.synth", Operation: profile.SetVolatile, Target: "filter.cutoff"},
			checkPlan: func(t *testing.T, got Plan) {
				t.Helper()
				if !got.DryRun || got.Target.Kind != PropertyTarget || got.Target.Scope.ID != "patch.edit" {
					t.Fatalf("unexpected plan target: %#v", got)
				}
				if got.Verification.Required || !got.Verification.Available || got.Verification.Method != "device-acknowledgement" || got.Verification.Confidence != "correlated-device-response" || got.Verification.Evidence.Target != "event:write-ack" {
					t.Fatalf("unexpected verification: %#v", got.Verification)
				}
				wantPhases := []string{"prepare", "execute", "verify"}
				if phaseKinds(got.Phases) == nil || !reflect.DeepEqual(phaseKinds(got.Phases), wantPhases) {
					t.Fatalf("phases = %#v, want %v", got.Phases, wantPhases)
				}
			},
		},
		{
			name:    "plans query action with response evidence",
			request: Request{Device: "example.synth", Operation: profile.Query, Target: "patch.request-current"},
			checkPlan: func(t *testing.T, got Plan) {
				t.Helper()
				if got.Target.Kind != ActionTarget || got.Verification.Method != "response" || !got.Verification.Available {
					t.Fatalf("unexpected query plan: %#v", got)
				}
			},
		},
		{
			name:     "rejects unknown device",
			request:  Request{Device: "other", Operation: profile.SetVolatile, Target: "filter.cutoff"},
			wantCode: ErrUnknownDevice,
		},
		{
			name:     "rejects unknown target",
			request:  Request{Device: "example.synth", Operation: profile.SetVolatile, Target: "missing"},
			wantCode: ErrUnknownTarget,
		},
		{
			name:     "rejects mismatched requested scope",
			request:  Request{Device: "example.synth", Scope: "patch.stored", Operation: profile.SetVolatile, Target: "filter.cutoff"},
			wantCode: ErrScopeMismatch,
		},
		{
			name:     "rejects target operation unsupported",
			request:  Request{Device: "example.synth", Operation: profile.Query, Target: "filter.cutoff"},
			wantCode: ErrUnsupportedOperation,
		},
		{
			name:     "requires persistent acknowledgement",
			request:  Request{Device: "example.synth", Operation: profile.WritePersistent, Target: "patch.replace-stored"},
			wantCode: ErrAcknowledgementRequired,
		},
		{
			name:     "requires destructive acknowledgement separately",
			request:  Request{Device: "example.synth", Operation: profile.WritePersistent, Target: "patch.replace-stored", Acknowledgements: Acknowledgements{Persistent: true}},
			wantCode: ErrAcknowledgementRequired,
		},
		{
			name:    "plans acknowledged destructive persistent write",
			request: Request{Device: "example.synth", Operation: profile.WritePersistent, Target: "patch.replace-stored", Acknowledgements: Acknowledgements{Persistent: true, Destructive: true}},
			checkPlan: func(t *testing.T, got Plan) {
				t.Helper()
				if !got.Safety.Persistent || !got.Safety.Destructive {
					t.Fatalf("safety = %#v", got.Safety)
				}
				wantAcknowledgements := []AcknowledgementKind{PersistentAcknowledgement, DestructiveAcknowledgement}
				if !reflect.DeepEqual(got.Safety.RequiredAcknowledgements, wantAcknowledgements) {
					t.Fatalf("acknowledgements = %v, want %v", got.Safety.RequiredAcknowledgements, wantAcknowledgements)
				}
				if got.Executable {
					t.Fatal("plan must never be executable")
				}
				if got.Verification.Confidence != "correlated-device-response" {
					t.Fatalf("verification confidence = %q", got.Verification.Confidence)
				}
				wantPhases := []string{"acknowledge", "prepare", "execute", "verify"}
				if !reflect.DeepEqual(phaseKinds(got.Phases), wantPhases) {
					t.Fatalf("phases = %#v, want %v", got.Phases, wantPhases)
				}
			},
		},
		{
			name: "silent rejection requires verification",
			mutate: func(p *profile.Profile) {
				p.Constraints = append(p.Constraints, profile.Constraint{Kind: "silent-rejection", AppliesTo: []string{"filter.cutoff"}, Description: "writes can be ignored"})
			},
			request: Request{Device: "example.synth", Operation: profile.SetVolatile, Target: "filter.cutoff"},
			checkPlan: func(t *testing.T, got Plan) {
				t.Helper()
				if !got.Verification.Required || !got.Verification.Available {
					t.Fatalf("verification = %#v", got.Verification)
				}
				if got.Phases[len(got.Phases)-1].Kind != "verify" || !got.Phases[len(got.Phases)-1].Required {
					t.Fatalf("phases = %#v", got.Phases)
				}
			},
		},
		{
			name: "rejects silent rejection when verification is unavailable",
			mutate: func(p *profile.Profile) {
				p.Properties[0].Verification = nil
				p.Constraints = append(p.Constraints, profile.Constraint{Kind: "silent-rejection", AppliesTo: []string{"filter.cutoff"}, Description: "writes can be ignored"})
			},
			request:  Request{Device: "example.synth", Operation: profile.SetVolatile, Target: "filter.cutoff"},
			wantCode: ErrVerificationUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := testProfile()
			if tt.mutate != nil {
				tt.mutate(&p)
			}
			planner, err := NewPlanner(&p)
			if err != nil {
				t.Fatalf("NewPlanner() error = %v", err)
			}
			got, err := planner.Plan(tt.request)
			if tt.wantCode != "" {
				if code := errorCode(err); code != tt.wantCode {
					t.Fatalf("Plan() error code = %q, want %q (err=%v)", code, tt.wantCode, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Plan() error = %v", err)
			}
			tt.checkPlan(t, got)
		})
	}
}

func TestNewPlannerRejectsInvalidProfile(t *testing.T) {
	p := testProfile()
	p.StateScopes[0].Operations = []profile.Operation{profile.SetVolatile}
	if _, err := NewPlanner(&p); err == nil {
		t.Fatal("NewPlanner() error = nil, want profile validation error")
	}
}

func TestPlannerClonesProfileAtConstruction(t *testing.T) {
	p := testProfile()
	planner, err := NewPlanner(&p)
	if err != nil {
		t.Fatalf("NewPlanner() error = %v", err)
	}
	// Caller-side mutation after validation must not alter a compiled planner.
	p.StateScopes[0].Operations = []profile.Operation{profile.Verify}
	p.Properties[0].Binding.Protocol = "attacker-protocol"
	p.Constraints = nil
	got, err := planner.Plan(Request{Device: p.ID, Operation: profile.SetVolatile, Target: "filter.cutoff"})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if got.Target.Binding.Protocol != "midi-cc" {
		t.Fatalf("binding was mutated through caller profile: %#v", got.Target.Binding)
	}
	_, err = planner.Plan(Request{Device: p.ID, Operation: profile.WritePersistent, Target: "patch.replace-stored", Acknowledgements: Acknowledgements{Persistent: true}})
	if code := errorCode(err); code != ErrAcknowledgementRequired {
		t.Fatalf("Plan() error code = %q, want %q (err=%v)", code, ErrAcknowledgementRequired, err)
	}
}

func TestPlannerDoesNotLeakBindingAddress(t *testing.T) {
	p := testProfile()
	p.Properties[0].Binding.Address = json.RawMessage(`{"cc":74}`)
	planner, err := NewPlanner(&p)
	if err != nil {
		t.Fatalf("NewPlanner() error = %v", err)
	}
	first, err := planner.Plan(Request{Device: p.ID, Operation: profile.SetVolatile, Target: "filter.cutoff"})
	if err != nil {
		t.Fatalf("first Plan() error = %v", err)
	}
	original := append([]byte(nil), first.Target.Binding.Address...)
	first.Target.Binding.Address[0] = '!'
	second, err := planner.Plan(Request{Device: p.ID, Operation: profile.SetVolatile, Target: "filter.cutoff"})
	if err != nil {
		t.Fatalf("second Plan() error = %v", err)
	}
	if !bytes.Equal(second.Target.Binding.Address, original) {
		t.Fatalf("later plan binding address was mutated: got %q, want %q", second.Target.Binding.Address, original)
	}
}

func TestPlannerRequiresTargetSpecificEvidenceForPersistentWrites(t *testing.T) {
	p := testProfile()
	p.Actions[1].Verification = nil
	planner, err := NewPlanner(&p)
	if err != nil {
		t.Fatalf("NewPlanner() error = %v", err)
	}
	_, err = planner.Plan(Request{Device: p.ID, Operation: profile.WritePersistent, Target: "patch.replace-stored", Acknowledgements: Acknowledgements{Persistent: true, Destructive: true}})
	if code := errorCode(err); code != ErrVerificationUnavailable {
		t.Fatalf("Plan() error code = %q, want %q (err=%v)", code, ErrVerificationUnavailable, err)
	}
}

func TestPlannerDerivesSensitiveScopeSafety(t *testing.T) {
	p := testProfile()
	p.StateScopes = append(p.StateScopes, profile.StateScope{ID: "device.calibration", Class: "calibration", Authority: "device-owned", Operations: []profile.Operation{profile.SetVolatile}})
	p.Properties = append(p.Properties, profile.Property{
		ID: "device.calibration.offset", Scope: "device.calibration", Value: profile.ValueSchema{Type: "integer"},
		Operations: []profile.Operation{profile.SetVolatile}, Binding: profile.Binding{Transport: "usb-midi", Protocol: "sysex"},
	})
	planner, err := NewPlanner(&p)
	if err != nil {
		t.Fatalf("NewPlanner() error = %v", err)
	}
	_, err = planner.Plan(Request{Device: p.ID, Operation: profile.SetVolatile, Target: "device.calibration.offset"})
	if code := errorCode(err); code != ErrAcknowledgementRequired {
		t.Fatalf("Plan() error code = %q, want %q (err=%v)", code, ErrAcknowledgementRequired, err)
	}
	_, err = planner.Plan(Request{Device: p.ID, Operation: profile.SetVolatile, Target: "device.calibration.offset", Acknowledgements: Acknowledgements{Persistent: true, Destructive: true}})
	if code := errorCode(err); code != ErrVerificationUnavailable {
		t.Fatalf("Plan() error code = %q, want %q (err=%v)", code, ErrVerificationUnavailable, err)
	}
}

func TestPlannerRejectsOutputOnlyQuery(t *testing.T) {
	p := testProfile()
	p.Transports[0].Direction = "output"
	p.Properties[0].Verification = nil
	p.Actions[1].Verification = nil
	planner, err := NewPlanner(&p)
	if err != nil {
		t.Fatalf("NewPlanner() error = %v", err)
	}
	_, err = planner.Plan(Request{Device: p.ID, Operation: profile.Query, Target: "patch.request-current"})
	if code := errorCode(err); code != ErrTransportDirection {
		t.Fatalf("Plan() error code = %q, want %q (err=%v)", code, ErrTransportDirection, err)
	}
}

func TestPlannerRejectsInputOnlyQuery(t *testing.T) {
	p := testProfile()
	p.Transports[0].Direction = "input"
	planner, err := NewPlanner(&p)
	if err != nil {
		t.Fatalf("NewPlanner() error = %v", err)
	}
	_, err = planner.Plan(Request{Device: p.ID, Operation: profile.Query, Target: "patch.request-current"})
	if code := errorCode(err); code != ErrTransportDirection {
		t.Fatalf("Plan() error code = %q, want %q (err=%v)", code, ErrTransportDirection, err)
	}
}

func TestPlannerPlanConstraintOrderingIsDeterministic(t *testing.T) {
	p := testProfile()
	p.Constraints = []profile.Constraint{
		{Kind: "pacing", AppliesTo: []string{"filter.cutoff"}, Description: "z"},
		{Kind: "silent-rejection", AppliesTo: []string{"filter.cutoff"}, Description: "a"},
		{Kind: "pacing", AppliesTo: []string{"filter.cutoff"}, Description: "b"},
	}
	planner, err := NewPlanner(&p)
	if err != nil {
		t.Fatalf("NewPlanner() error = %v", err)
	}
	got, err := planner.Plan(Request{Device: p.ID, Operation: profile.SetVolatile, Target: "filter.cutoff"})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	want := []AppliedConstraint{
		{Kind: "pacing", Description: "b"},
		{Kind: "pacing", Description: "z"},
		{Kind: "silent-rejection", Description: "a"},
	}
	if !reflect.DeepEqual(got.Safety.Constraints, want) {
		t.Fatalf("constraints = %#v, want %#v", got.Safety.Constraints, want)
	}
}

func testProfile() profile.Profile {
	return profile.Profile{
		Schema:       profile.SchemaV0Alpha1,
		ID:           "example.synth",
		Manufacturer: "Example",
		Model:        "Synth",
		Coverage: profile.Coverage{
			Level:      "partial",
			Confidence: "spec-validated",
			Sources:    []profile.Source{{Title: "Manual", URL: "https://example.test/manual", Kind: "manufacturer"}},
		},
		Transports: []profile.Transport{{ID: "usb-midi", Kind: "midi1", Direction: "duplex"}},
		StateScopes: []profile.StateScope{
			{ID: "patch.edit", Class: "edit-buffer", Authority: "device-owned", Operations: []profile.Operation{profile.Query, profile.SetVolatile, profile.Verify}},
			{ID: "patch.stored", Class: "stored-program", Authority: "device-owned", Operations: []profile.Operation{profile.WritePersistent, profile.Verify}},
		},
		Properties: []profile.Property{{
			ID: "filter.cutoff", Scope: "patch.edit", Value: profile.ValueSchema{Type: "integer"},
			Operations: []profile.Operation{profile.SetVolatile}, Binding: profile.Binding{Transport: "usb-midi", Protocol: "midi-cc"},
			Verification: &profile.Verification{Method: "device-acknowledgement", Target: "event:write-ack", Correlation: "request-id", Description: "acknowledge the parameter write"},
		}},
		Actions: []profile.Action{
			{ID: "patch.request-current", Scope: "patch.edit", Operations: []profile.Operation{profile.Query}, Binding: profile.Binding{Transport: "usb-midi", Protocol: "sysex"}},
			{ID: "patch.replace-stored", Scope: "patch.stored", Operations: []profile.Operation{profile.WritePersistent}, Binding: profile.Binding{Transport: "usb-midi", Protocol: "sysex"}, Verification: &profile.Verification{Method: "echo", Target: "event:write-ack", Correlation: "payload-match", Description: "echo the stored patch selector"}},
		},
		Events:      []profile.Event{{ID: "write-ack", Scope: "patch.edit", Binding: profile.Binding{Transport: "usb-midi", Protocol: "sysex"}}},
		Constraints: []profile.Constraint{{Kind: "destructive", AppliesTo: []string{"patch.replace-stored"}, Description: "persistent replacement"}},
	}
}

func errorCode(err error) string {
	var planErr *PlanError
	if errors.As(err, &planErr) {
		return planErr.Code
	}
	return ""
}

func phaseKinds(phases []Phase) []string {
	result := make([]string, len(phases))
	for i, phase := range phases {
		result[i] = phase.Kind
	}
	return result
}
