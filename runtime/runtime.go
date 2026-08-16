// Package runtime turns a semantic request and device profile into a safe,
// deterministic dry-run execution plan. It deliberately performs no I/O.
package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/misofm/dave/profile"
)

// Request expresses an operation in device-profile terms. Payload remains
// opaque here: a protocol adapter owns wire encoding and value decoding.
type Request struct {
	ID               string            `json:"id,omitempty"`
	Device           string            `json:"device"`
	Operation        profile.Operation `json:"operation"`
	Target           string            `json:"target"`
	Scope            string            `json:"scope,omitempty"`
	Payload          json.RawMessage   `json:"payload,omitempty"`
	Acknowledgements Acknowledgements  `json:"acknowledgements,omitempty"`
}

// Acknowledgements capture user intent for a dry-run plan. They are never
// executable authority: a future executor must obtain independently issued,
// plan-bound authorization before it can cause physical I/O.
type Acknowledgements struct {
	Persistent  bool `json:"persistent,omitempty"`
	Destructive bool `json:"destructive,omitempty"`
}

// Planner binds an immutable device profile to semantic planning requests.
type Planner struct {
	profile    *profile.Profile
	members    map[string]member
	transports map[string]profile.Transport
}

// NewPlanner validates a profile before it is trusted for authorization or
// capability decisions.
func NewPlanner(p *profile.Profile) (*Planner, error) {
	if p == nil {
		return nil, errors.New("profile is required")
	}
	if err := p.Validate(); err != nil {
		return nil, fmt.Errorf("invalid profile: %w", err)
	}
	cloned, err := p.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone profile: %w", err)
	}
	planner := &Planner{
		profile:    cloned,
		members:    make(map[string]member, len(cloned.Properties)+len(cloned.Actions)),
		transports: make(map[string]profile.Transport, len(cloned.Transports)),
	}
	for _, transport := range cloned.Transports {
		planner.transports[transport.ID] = transport
	}
	for _, property := range cloned.Properties {
		planner.members[property.ID] = member{id: property.ID, kind: PropertyTarget, scope: planner.scope(property.Scope), operations: property.Operations, binding: property.Binding, verification: property.Verification}
	}
	for _, action := range cloned.Actions {
		planner.members[action.ID] = member{id: action.ID, kind: ActionTarget, scope: planner.scope(action.Scope), operations: action.Operations, binding: action.Binding, verification: action.Verification}
	}
	return planner, nil
}

// Plan is a transport-neutral plan. DryRun is always true because this package
// is intentionally unable to send bytes or mutate a device.
type Plan struct {
	RequestID    string                  `json:"requestId,omitempty"`
	Device       string                  `json:"device"`
	Target       Target                  `json:"target"`
	Operation    profile.Operation       `json:"operation"`
	DryRun       bool                    `json:"dryRun"`
	Executable   bool                    `json:"executable"`
	Safety       Safety                  `json:"safety"`
	Phases       []Phase                 `json:"phases"`
	Verification VerificationRequirement `json:"verification"`
}

// Target identifies the resolved profile member. Binding is intentionally
// included so a later protocol adapter can be chosen without resolving names
// a second time.
type Target struct {
	Kind    TargetKind      `json:"kind"`
	ID      string          `json:"id"`
	Scope   Scope           `json:"scope"`
	Binding profile.Binding `json:"binding"`
}

type TargetKind string

const (
	PropertyTarget TargetKind = "property"
	ActionTarget   TargetKind = "action"
)

type Scope struct {
	ID        string `json:"id"`
	Class     string `json:"class"`
	Authority string `json:"authority"`
}

// Safety records the policy decisions that an executor must preserve.
type Safety struct {
	Persistent               bool                  `json:"persistent"`
	Destructive              bool                  `json:"destructive"`
	RequiredAcknowledgements []AcknowledgementKind `json:"requiredAcknowledgements,omitempty"`
	Constraints              []AppliedConstraint   `json:"constraints,omitempty"`
}

type AcknowledgementKind string

const (
	PersistentAcknowledgement  AcknowledgementKind = "persistent"
	DestructiveAcknowledgement AcknowledgementKind = "destructive"
)

type AppliedConstraint struct {
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

// Phase makes required preflight, execution, and verification work explicit.
// This runtime never carries out a phase.
type Phase struct {
	Order       int    `json:"order"`
	Kind        string `json:"kind"`
	Required    bool   `json:"required"`
	Description string `json:"description"`
}

// VerificationRequirement specifies the evidence an eventual executor must
// obtain. "unavailable" is deliberate: it prevents an adapter from claiming
// a device state transition was confirmed when the profile does not provide a
// confirmation method.
type VerificationRequirement struct {
	Required   bool                  `json:"required"`
	Available  bool                  `json:"available"`
	Method     string                `json:"method"`
	Confidence string                `json:"confidence"`
	Reason     string                `json:"reason,omitempty"`
	Evidence   *VerificationEvidence `json:"evidence,omitempty"`
}

// VerificationEvidence is the exact profile evidence an executor must match,
// rather than an unrelated scope-wide capability.
type VerificationEvidence struct {
	Method      string `json:"method"`
	Target      string `json:"target"`
	Correlation string `json:"correlation,omitempty"`
	Description string `json:"description"`
}

// PlanError has stable machine-readable codes for callers such as a CLI, MCP
// server, or generated UI.
type PlanError struct {
	Code    string
	Message string
}

func (e *PlanError) Error() string { return e.Message }

const (
	ErrInvalidRequest          = "invalid-request"
	ErrUnknownDevice           = "unknown-device"
	ErrUnknownTarget           = "unknown-target"
	ErrAmbiguousTarget         = "ambiguous-target"
	ErrScopeMismatch           = "scope-mismatch"
	ErrUnsupportedOperation    = "unsupported-operation"
	ErrAcknowledgementRequired = "acknowledgement-required"
	ErrVerificationUnavailable = "verification-unavailable"
	ErrTransportDirection      = "transport-direction-mismatch"
)

// Plan resolves a request and returns a deterministic, dry-run-only plan.
func (p *Planner) Plan(request Request) (Plan, error) {
	if request.Device == "" || request.Target == "" || request.Operation == "" {
		return Plan{}, planError(ErrInvalidRequest, "device, target, and operation are required")
	}
	if request.Device != p.profile.ID {
		return Plan{}, planError(ErrUnknownDevice, "request device %q does not match profile %q", request.Device, p.profile.ID)
	}

	member, err := p.resolve(request.Target)
	if err != nil {
		return Plan{}, err
	}
	if request.Scope != "" && request.Scope != member.scope.ID {
		return Plan{}, planError(ErrScopeMismatch, "target %q belongs to scope %q, not %q", request.Target, member.scope.ID, request.Scope)
	}
	if !supports(member.operations, request.Operation) {
		return Plan{}, planError(ErrUnsupportedOperation, "target %q does not support operation %q", request.Target, request.Operation)
	}
	if !supports(member.scope.Operations, request.Operation) {
		return Plan{}, planError(ErrUnsupportedOperation, "scope %q does not support operation %q", member.scope.ID, request.Operation)
	}
	if err := p.validateTransportDirection(member.binding.Transport, request.Operation); err != nil {
		return Plan{}, err
	}

	constraints := p.constraintsFor(member.id, member.scope.ID)
	persistent := isPersistent(request.Operation) || (isMutation(request.Operation) && isPersistentScope(member.scope.Class))
	destructive := hasConstraint(constraints, "destructive") || hasConstraint(constraints, "safety-critical") || (isMutation(request.Operation) && isSensitiveScope(member.scope.Class))
	required := requiredAcknowledgement(persistent, destructive)
	if persistent && !request.Acknowledgements.Persistent {
		return Plan{}, planError(ErrAcknowledgementRequired, "operation %q on %q requires persistent acknowledgement", request.Operation, member.id)
	}
	if destructive && !request.Acknowledgements.Destructive {
		return Plan{}, planError(ErrAcknowledgementRequired, "target %q requires destructive acknowledgement", member.id)
	}

	verification := verificationFor(member, request.Operation, constraints, persistent, destructive)
	if verification.Required && !verification.Available {
		return Plan{}, planError(ErrVerificationUnavailable, "target %q requires verification but scope %q cannot verify it", member.id, member.scope.ID)
	}

	safety := Safety{
		Persistent:               persistent,
		Destructive:              destructive,
		RequiredAcknowledgements: required,
		Constraints:              constraints,
	}
	return Plan{
		RequestID: request.ID,
		Device:    p.profile.ID,
		Target: Target{
			Kind:    member.kind,
			ID:      member.id,
			Scope:   Scope{ID: member.scope.ID, Class: member.scope.Class, Authority: member.scope.Authority},
			Binding: cloneBinding(member.binding),
		},
		Operation:    request.Operation,
		DryRun:       true,
		Executable:   false,
		Safety:       safety,
		Phases:       phasesFor(required, constraints, verification),
		Verification: verification,
	}, nil
}

func cloneBinding(binding profile.Binding) profile.Binding {
	cloned := binding
	cloned.Address = append(json.RawMessage(nil), binding.Address...)
	return cloned
}

type member struct {
	id           string
	kind         TargetKind
	scope        profile.StateScope
	operations   []profile.Operation
	binding      profile.Binding
	verification *profile.Verification
}

func (p *Planner) resolve(target string) (member, error) {
	match, exists := p.members[target]
	if !exists {
		return member{}, planError(ErrUnknownTarget, "profile %q has no target %q", p.profile.ID, target)
	}
	return match, nil
}

func (p *Planner) scope(id string) profile.StateScope {
	for _, scope := range p.profile.StateScopes {
		if scope.ID == id {
			return scope
		}
	}
	return profile.StateScope{}
}

func (p *Planner) validateTransportDirection(id string, operation profile.Operation) error {
	transport, exists := p.transports[id]
	if !exists {
		return planError(ErrInvalidRequest, "target references unknown transport %q", id)
	}
	requiresInput := operation == profile.Observe || operation == profile.Query || operation == profile.Subscribe || operation == profile.Enumerate || operation == profile.Backup || operation == profile.Verify
	requiresOutput := operation == profile.Query || operation == profile.SetVolatile || operation == profile.WritePersistent || operation == profile.Restore || operation == profile.Verify
	if requiresInput && transport.Direction == "output" {
		return planError(ErrTransportDirection, "operation %q requires input from transport %q", operation, id)
	}
	if requiresOutput && transport.Direction == "input" {
		return planError(ErrTransportDirection, "operation %q requires output to transport %q", operation, id)
	}
	return nil
}

func (p *Planner) constraintsFor(target, scope string) []AppliedConstraint {
	result := make([]AppliedConstraint, 0)
	for _, constraint := range p.profile.Constraints {
		if appliesTo(constraint, target, scope) {
			result = append(result, AppliedConstraint{Kind: constraint.Kind, Description: constraint.Description})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Kind == result[j].Kind {
			return result[i].Description < result[j].Description
		}
		return result[i].Kind < result[j].Kind
	})
	return result
}

func appliesTo(constraint profile.Constraint, target, scope string) bool {
	if len(constraint.AppliesTo) == 0 {
		return true
	}
	for _, appliesTo := range constraint.AppliesTo {
		if appliesTo == "target:"+target || appliesTo == "scope:"+scope || appliesTo == target || appliesTo == scope {
			return true
		}
	}
	return false
}

func supports(operations []profile.Operation, wanted profile.Operation) bool {
	for _, operation := range operations {
		if operation == wanted {
			return true
		}
	}
	return false
}

func isPersistent(operation profile.Operation) bool {
	return operation == profile.WritePersistent || operation == profile.Restore
}

func isMutation(operation profile.Operation) bool {
	return operation == profile.SetVolatile || operation == profile.WritePersistent || operation == profile.Restore
}

func isPersistentScope(class string) bool {
	switch class {
	case "stored-program", "bank", "global", "project", "assets", "calibration", "firmware":
		return true
	default:
		return false
	}
}

func isSensitiveScope(class string) bool {
	return class == "calibration" || class == "firmware"
}

func requiredAcknowledgement(persistent, destructive bool) []AcknowledgementKind {
	result := make([]AcknowledgementKind, 0, 2)
	if persistent {
		result = append(result, PersistentAcknowledgement)
	}
	if destructive {
		result = append(result, DestructiveAcknowledgement)
	}
	return result
}

func hasConstraint(constraints []AppliedConstraint, kind string) bool {
	for _, constraint := range constraints {
		if constraint.Kind == kind {
			return true
		}
	}
	return false
}

func verificationFor(member member, operation profile.Operation, constraints []AppliedConstraint, persistent, destructive bool) VerificationRequirement {
	if operation == profile.Query || operation == profile.Observe || operation == profile.Enumerate || operation == profile.Backup {
		return VerificationRequirement{Available: true, Method: "response", Confidence: "requested-state", Evidence: &VerificationEvidence{Method: "response", Target: "target:" + member.id, Description: "response to the resolved request"}}
	}
	if operation == profile.Subscribe {
		return VerificationRequirement{Available: true, Method: "event", Confidence: "subscription-established", Evidence: &VerificationEvidence{Method: "event", Target: "target:" + member.id, Description: "subscription established for the resolved request"}}
	}

	required := isMutation(operation) && (hasConstraint(constraints, "silent-rejection") || persistent || destructive)
	if member.verification != nil {
		evidence := &VerificationEvidence{Method: member.verification.Method, Target: member.verification.Target, Correlation: member.verification.Correlation, Description: member.verification.Description}
		return VerificationRequirement{Required: required, Available: true, Method: member.verification.Method, Confidence: verificationConfidence(member.verification.Method), Evidence: evidence}
	}
	return VerificationRequirement{
		Required:   required,
		Available:  false,
		Method:     "unavailable",
		Confidence: "unverified",
		Reason:     "resolved target does not declare verification evidence",
	}
}

func verificationConfidence(method string) string {
	switch method {
	case "readback":
		return "readback-match"
	case "device-acknowledgement", "echo":
		return "correlated-device-response"
	default:
		return "unverified"
	}
}

func phasesFor(acknowledgements []AcknowledgementKind, constraints []AppliedConstraint, verification VerificationRequirement) []Phase {
	phases := make([]Phase, 0, 4)
	order := 1
	if len(acknowledgements) > 0 {
		phases = append(phases, Phase{Order: order, Kind: "acknowledge", Required: true, Description: "record explicit planning acknowledgement for " + joinAcknowledgement(acknowledgements)})
		order++
	}
	prepare := "validate semantic payload and encode the resolved binding"
	if hasConstraint(constraints, "pacing") {
		prepare += "; enforce profile pacing"
	}
	phases = append(phases, Phase{Order: order, Kind: "prepare", Required: true, Description: prepare})
	order++
	phases = append(phases, Phase{Order: order, Kind: "execute", Required: true, Description: "send no bytes in dry-run; executor performs the resolved operation"})
	order++
	if verification.Required || verification.Available {
		phases = append(phases, Phase{Order: order, Kind: "verify", Required: verification.Required, Description: verification.Method})
	}
	return phases
}

func joinAcknowledgement(kinds []AcknowledgementKind) string {
	if len(kinds) == 1 {
		return string(kinds[0])
	}
	result := ""
	for i, kind := range kinds {
		if i > 0 {
			result += "+"
		}
		result += string(kind)
	}
	return result
}

func planError(code, format string, args ...any) *PlanError {
	return &PlanError{Code: code, Message: fmt.Sprintf(format, args...)}
}
