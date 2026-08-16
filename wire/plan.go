// Package wire compiles a validated semantic plan into inspectable wire frames.
// It never opens a transport or sends data to hardware.
package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/misofm/dave/device/circuittracks"
	"github.com/misofm/dave/device/take5"
	"github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/internal/strictjson"
	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/protocol"
	"github.com/misofm/dave/runtime"
)

const SchemaV0Alpha1 = "urn:dave:wire-plan:v0alpha1"

const MaxPayloadBytes = 1 << 20

// Plan combines the semantic policy decision with the exact frames an
// executor would eventually send. It remains a dry run by construction.
type Plan struct {
	Schema       string           `json:"schema"`
	Semantic     runtime.Plan     `json:"semantic"`
	Frames       []Frame          `json:"frames"`
	Verification VerificationPlan `json:"verification"`
}

// Frame is an ordered, transport-bound byte sequence. Bytes are represented as
// JSON integers instead of base64 so a human can audit the exact message.
type Frame struct {
	Order                         int    `json:"order"`
	Phase                         string `json:"phase"`
	Transport                     string `json:"transport"`
	Protocol                      string `json:"protocol"`
	Bytes                         []int  `json:"bytes"`
	MinimumDelayAfterMilliseconds int    `json:"minimumDelayAfterMilliseconds,omitempty"`
	Description                   string `json:"description"`
}

// VerificationStatus separates a profile declaration from a verification
// procedure Dave can actually compile and audit. A profile link alone is not
// proof that an executor has a request, matcher, correlation rule, or timeout.
type VerificationStatus string

const (
	VerificationNotSpecified        VerificationStatus = "not-specified"
	VerificationSpecifiedUncompiled VerificationStatus = "specified-uncompiled"
	VerificationCompiled            VerificationStatus = "compiled"
)

// VerificationPlan records verification compilation at the wire boundary.
// SpecifiedUncompiled is intentionally not operationally usable: a future
// executor must refuse to claim verification until Status is Compiled.
type VerificationPlan struct {
	Status   VerificationStatus    `json:"status"`
	Reason   string                `json:"reason,omitempty"`
	Compiled *CompiledVerification `json:"compiled,omitempty"`
}

// CompiledVerification has all information needed by a future executor to
// issue the ordered verification request and evaluate one bounded response.
// It contains no transport handle and cannot perform I/O.
type CompiledVerification struct {
	RequestFrameOrder int                 `json:"requestFrameOrder"`
	Response          ResponseExpectation `json:"response"`
	Timeout           TimeoutPolicy       `json:"timeout"`
}

// TimeoutPolicy records both the wait bound and where it came from. A
// framework default is deliberately not represented as a device guarantee.
type TimeoutPolicy struct {
	Milliseconds int    `json:"milliseconds"`
	Source       string `json:"source"`
	Description  string `json:"description"`
}

// ResponseExpectation is a serializable, bounded Circuit Tracks readback
// matcher. ExpectedPayload is represented as integers for the same auditability
// as Frame.Bytes.
type ResponseExpectation struct {
	Matcher         string `json:"matcher"`
	MaximumBytes    int    `json:"maximumBytes"`
	ExpectedKind    string `json:"expectedKind"`
	ExpectedPart    string `json:"expectedPart"`
	ExpectedPayload []int  `json:"expectedPayload"`
}

const (
	CircuitTracksCurrentPatchPayloadMatcher = "circuit-tracks-current-patch-payload-match"
	circuitTracksReplacementMessageSize     = circuittracks.PatchSize + 10
	// DefaultCircuitTracksReadbackTimeoutMilliseconds is Dave's conservative
	// executor wait limit when neither the profile nor the patch protocol
	// specifies a response deadline. It is not a claim about device timing.
	DefaultCircuitTracksReadbackTimeoutMilliseconds = 1500
)

// Match evaluates one candidate response without I/O. It first enforces the
// serialized maximum, then delegates syntax and field validation to the strict
// Circuit Tracks decoder before applying the declared part and payload match.
func (e ResponseExpectation) Match(response []byte) error {
	if e.Matcher != CircuitTracksCurrentPatchPayloadMatcher {
		return matchError(ErrResponseExpectation, "unsupported response matcher %q", e.Matcher)
	}
	if e.MaximumBytes != circuitTracksReplacementMessageSize {
		return matchError(ErrResponseExpectation, "maximum response size must be %d bytes", circuitTracksReplacementMessageSize)
	}
	if len(response) > e.MaximumBytes {
		return matchError(ErrResponseTooLarge, "response is %d bytes, exceeds matcher maximum of %d", len(response), e.MaximumBytes)
	}
	if e.ExpectedKind != "replace-current-patch" {
		return matchError(ErrResponseExpectation, "unsupported expected response kind %q", e.ExpectedKind)
	}
	part, err := parseCircuitPart(e.ExpectedPart)
	if err != nil {
		return matchError(ErrResponseExpectation, "invalid expected part: %v", err)
	}
	expectedPayload, err := expectationBytes(e.ExpectedPayload)
	if err != nil {
		return err
	}

	decoded, err := circuittracks.DecodePatchMessage(response)
	if err != nil {
		return matchError(ErrMalformedResponse, "invalid Circuit Tracks readback: %v", err)
	}
	if decoded.Kind != circuittracks.ReplaceCurrentPatch {
		return matchError(ErrUnexpectedResponseKind, "readback kind %d is not a current-patch replacement", decoded.Kind)
	}
	if decoded.Part != part {
		return matchError(ErrUnexpectedResponsePart, "readback part %d does not match expected part %d", decoded.Part, part)
	}
	if !bytes.Equal(decoded.Patch, expectedPayload) {
		return matchError(ErrResponsePayloadMismatch, "readback patch does not match the requested replacement payload")
	}
	return nil
}

const (
	ErrResponseExpectation     = "response-expectation"
	ErrResponseTooLarge        = "response-too-large"
	ErrMalformedResponse       = "malformed-response"
	ErrUnexpectedResponseKind  = "unexpected-response-kind"
	ErrUnexpectedResponsePart  = "unexpected-response-part"
	ErrResponsePayloadMismatch = "response-payload-mismatch"
)

// MatchError has stable codes for a future executor's response-processing
// boundary. It remains separate from Build errors because a response is not
// available while a dry-run plan is constructed.
type MatchError struct {
	Code    string
	Message string
}

func (e *MatchError) Error() string { return e.Message }

// Error has a stable code suitable for CLI, MCP, and generated UI callers.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

const (
	ErrSemanticPlan       = "semantic-plan"
	ErrUnsupportedBinding = "unsupported-binding"
	ErrInvalidAddress     = "invalid-address"
	ErrInvalidPayload     = "invalid-payload"
	ErrValueOutOfRange    = "value-out-of-range"
	ErrEncoding           = "encoding"
)

// Build resolves policy through the runtime planner, then encodes the resolved
// binding. Neither step has access to physical I/O.
func Build(p *profile.Profile, request runtime.Request) (Plan, error) {
	if len(request.Payload) > MaxPayloadBytes {
		return Plan{}, wireError(ErrInvalidPayload, "payload exceeds maximum size of %d bytes", MaxPayloadBytes)
	}
	validated, err := cloneProfile(p)
	if err != nil {
		return Plan{}, wireError(ErrSemanticPlan, "invalid profile: %v", err)
	}
	if err := validateProfileBindings(validated); err != nil {
		return Plan{}, err
	}
	planner, err := runtime.NewPlanner(validated)
	if err != nil {
		return Plan{}, wireError(ErrSemanticPlan, "%v", err)
	}
	semantic, err := planner.Plan(request)
	if err != nil {
		var planErr *runtime.PlanError
		if errors.As(err, &planErr) {
			return Plan{}, wireError(planErr.Code, "%s", planErr.Message)
		}
		return Plan{}, wireError(ErrSemanticPlan, "%v", err)
	}

	if err := validateOutboundTransport(validated, semantic.Target.Binding); err != nil {
		return Plan{}, err
	}
	frames, err := encode(validated, semantic, request)
	if err != nil {
		return Plan{}, err
	}
	verification, verificationFrames := compileVerification(validated, semantic, request, len(frames))
	frames = append(frames, verificationFrames...)
	for index := range frames {
		frames[index].Order = index + 1
	}

	if verification.Compiled != nil {
		verification.Compiled.RequestFrameOrder = len(frames) - len(verificationFrames) + 1
	}
	return Plan{Schema: SchemaV0Alpha1, Semantic: semantic, Frames: frames, Verification: verification}, nil
}

// compileVerification is deliberately narrower than profile validation. The
// semantic plan can identify generic verification evidence, but only a device codec
// can turn that evidence into a request, bounded response matcher, and wait
// policy. Unsupported declarations remain visible as specified-uncompiled.
func compileVerification(p *profile.Profile, semantic runtime.Plan, request runtime.Request, frameCount int) (VerificationPlan, []Frame) {
	if !semantic.Verification.Available || semantic.Verification.Evidence == nil {
		return VerificationPlan{Status: VerificationNotSpecified}, nil
	}
	plan := VerificationPlan{
		Status: VerificationSpecifiedUncompiled,
		Reason: "semantic plan identifies verification evidence, but no device-specific verification procedure was compiled",
	}
	if semantic.Target.Binding.Protocol != "novation-sysex" || p.ID != "novation.circuit-tracks" {
		return plan, nil
	}
	compiled, frame, reason := compileCircuitTracksReadback(p, semantic, request)
	if reason != "" {
		plan.Reason = reason
		return plan, nil
	}
	compiled.RequestFrameOrder = frameCount + 1
	plan.Status = VerificationCompiled
	plan.Reason = ""
	plan.Compiled = &compiled
	return plan, []Frame{frame}
}

func compileCircuitTracksReadback(p *profile.Profile, semantic runtime.Plan, request runtime.Request) (CompiledVerification, Frame, string) {
	if request.Operation != profile.SetVolatile || semantic.Verification.Method != "readback" {
		return CompiledVerification{}, Frame{}, "Circuit Tracks codec only compiles readback verification for volatile current-patch replacement"
	}
	if semantic.Verification.Evidence.Target != "target:synth.patch.request-current" {
		return CompiledVerification{}, Frame{}, "Circuit Tracks current-patch verification must target target:synth.patch.request-current"
	}
	if semantic.Verification.Evidence.Correlation != "payload-match" {
		return CompiledVerification{}, Frame{}, "Circuit Tracks current-patch verification requires payload-match correlation"
	}
	var writeAddress circuitTracksAddress
	if err := decodeStrict(semantic.Target.Binding.Address, &writeAddress); err != nil || writeAddress.Operation != "replace-current-patch" {
		return CompiledVerification{}, Frame{}, "resolved target is not a Circuit Tracks current-patch replacement"
	}
	var writePayload circuitReplaceCurrentPayload
	if err := decodeStrict(request.Payload, &writePayload); err != nil {
		return CompiledVerification{}, Frame{}, "Circuit Tracks replacement payload could not be decoded for verification"
	}
	part, err := parseCircuitPart(writePayload.Part)
	if err != nil {
		return CompiledVerification{}, Frame{}, "Circuit Tracks replacement part could not be resolved for verification"
	}
	if len(writePayload.Patch) != circuittracks.PatchSize {
		return CompiledVerification{}, Frame{}, "Circuit Tracks replacement payload does not have the documented patch size"
	}

	readback, exists := actionByID(p, "synth.patch.request-current")
	if !exists {
		return CompiledVerification{}, Frame{}, "profile readback target is absent"
	}
	if readback.Scope != semantic.Target.Scope.ID || !hasOnlyOperation(readback.Operations, profile.Query) {
		return CompiledVerification{}, Frame{}, "profile readback target is not a same-scope query"
	}
	if readback.Binding.Transport != semantic.Target.Binding.Transport || readback.Binding.Protocol != "novation-sysex" {
		return CompiledVerification{}, Frame{}, "profile readback target does not use the replacement transport and protocol"
	}
	if !inputCapableTransport(p, readback.Binding.Transport) {
		return CompiledVerification{}, Frame{}, "profile readback transport is not input-capable"
	}
	var readbackAddress circuitTracksAddress
	if err := decodeStrict(readback.Binding.Address, &readbackAddress); err != nil || readbackAddress.Operation != "patch-dump-request" || readbackAddress.PayloadBytes != nil {
		return CompiledVerification{}, Frame{}, "profile readback target is not a Circuit Tracks current-patch request"
	}

	message, err := circuittracks.CurrentPatchRequest(part)
	if err != nil {
		return CompiledVerification{}, Frame{}, "Circuit Tracks readback request could not be encoded"
	}
	frame := newFrame(readback.Binding, "novation.circuit-tracks.sysex", message, int(circuittracks.MinimumInterMessageSpacing.Milliseconds()), "verify current Circuit Tracks patch for "+writePayload.Part)
	frame.Phase = "verify"
	return CompiledVerification{
		Response: ResponseExpectation{
			Matcher:         CircuitTracksCurrentPatchPayloadMatcher,
			MaximumBytes:    circuitTracksReplacementMessageSize,
			ExpectedKind:    "replace-current-patch",
			ExpectedPart:    writePayload.Part,
			ExpectedPayload: intsFromBytes(writePayload.Patch),
		},
		Timeout: TimeoutPolicy{
			Milliseconds: DefaultCircuitTracksReadbackTimeoutMilliseconds,
			Source:       "dave-framework-default",
			Description:  "No response timeout is specified by the profile or Circuit Tracks patch protocol; this limits an executor wait and is not a device guarantee.",
		},
	}, frame, ""
}

func actionByID(p *profile.Profile, id string) (profile.Action, bool) {
	for _, action := range p.Actions {
		if action.ID == id {
			return action, true
		}
	}
	return profile.Action{}, false
}

func inputCapableTransport(p *profile.Profile, id string) bool {
	for _, transport := range p.Transports {
		if transport.ID == id {
			return transport.Direction == "input" || transport.Direction == "duplex"
		}
	}
	return false
}

func intsFromBytes(values []byte) []int {
	result := make([]int, len(values))
	for index, value := range values {
		result[index] = int(value)
	}
	return result
}

func expectationBytes(values []int) ([]byte, error) {
	if len(values) != circuittracks.PatchSize {
		return nil, matchError(ErrResponseExpectation, "expected payload must contain exactly %d bytes", circuittracks.PatchSize)
	}
	result := make([]byte, len(values))
	for index, value := range values {
		if value < 0 || value > 0x7f {
			return nil, matchError(ErrResponseExpectation, "expected payload byte %d is not 7-bit", index)
		}
		result[index] = byte(value)
	}
	return result, nil
}

func validateProfileBindings(p *profile.Profile) error {
	for _, property := range p.Properties {
		if err := validatePropertyBinding(property); err != nil {
			return bindingValidationError("property", property.ID, err)
		}
	}
	for _, action := range p.Actions {
		if err := validateActionBinding(p.ID, action); err != nil {
			return bindingValidationError("action", action.ID, err)
		}
	}
	return nil
}

func validatePropertyBinding(property profile.Property) error {
	switch property.Binding.Protocol {
	case "midi-cc":
		if err := validateMIDIValueDomain(property.Value, 0x7f); err != nil {
			return fmt.Errorf("midi-cc value: %w", err)
		}
		var address controlChangeAddress
		if err := decodeStrict(property.Binding.Address, &address); err != nil {
			return fmt.Errorf("midi-cc address: %w", err)
		}
		if address.CC == nil {
			return errors.New("midi-cc address requires cc")
		}
		return validateChannelBinding(channelAddress{Channel: address.Channel, Channels: address.Channels}, func(channel int) error {
			_, err := protocol.ControlChange(channel, *address.CC, 0)
			return err
		})
	case "midi-nrpn":
		if err := validateMIDIValueDomain(property.Value, 0x3fff); err != nil {
			return fmt.Errorf("midi-nrpn value: %w", err)
		}
		var address nrpnAddress
		if err := decodeStrict(property.Binding.Address, &address); err != nil {
			return fmt.Errorf("midi-nrpn address: %w", err)
		}
		if address.Parameter == nil {
			return errors.New("midi-nrpn address requires parameter")
		}
		return validateChannelBinding(channelAddress{Channel: address.Channel, Channels: address.Channels}, func(channel int) error {
			_, err := protocol.NRPNMessages(channel, *address.Parameter, 0)
			return err
		})
	default:
		return wireError(ErrUnsupportedBinding, "unsupported property protocol %q", property.Binding.Protocol)
	}
}

func validateMIDIValueDomain(value profile.ValueSchema, maximum int64) error {
	switch value.Type {
	case "integer":
		if value.Minimum == nil || value.Maximum == nil {
			return errors.New("integer binding requires explicit minimum and maximum")
		}
		if math.Trunc(*value.Minimum) != *value.Minimum || math.Trunc(*value.Maximum) != *value.Maximum {
			return errors.New("integer binding bounds must be whole numbers")
		}
		if *value.Minimum < 0 || *value.Maximum > float64(maximum) {
			return fmt.Errorf("integer domain must fit 0..%d", maximum)
		}
	case "enum":
		for _, candidate := range value.Enum {
			number, ok := integerValue(candidate.Value)
			if !ok || number < 0 || number > maximum {
				return fmt.Errorf("enum value %v must be an integer in 0..%d", candidate.Value, maximum)
			}
		}
	default:
		return fmt.Errorf("unsupported MIDI value type %q", value.Type)
	}
	return nil
}

func integerValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case float64:
		const maximumExactFloatInteger = float64(1 << 53)
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed < -maximumExactFloatInteger || typed > maximumExactFloatInteger {
			return 0, false
		}
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func validateActionBinding(deviceID string, action profile.Action) error {
	if action.Binding.Protocol == "yamaha-m-sysex" && isYamahaMProfile(deviceID) {
		var address yamahaMAddress
		if err := decodeStrict(action.Binding.Address, &address); err != nil {
			return fmt.Errorf("Yamaha M address: %w", err)
		}
		if !hasOnlyOperation(action.Operations, profile.Query) {
			return errors.New("Yamaha M SysEx action must declare only query")
		}
		switch address.Operation {
		case "identity-request", "performance-name-request", "performance-bulk-request":
			return nil
		default:
			return fmt.Errorf("unsupported Yamaha M operation %q", address.Operation)
		}
	}
	if action.Binding.Protocol == "sequential-take5-sysex" && deviceID == "sequential.take-5" {
		var address take5Address
		if err := decodeStrict(action.Binding.Address, &address); err != nil {
			return fmt.Errorf("Take 5 address: %w", err)
		}
		if !hasOnlyOperation(action.Operations, profile.Query) {
			return errors.New("Take 5 SysEx action must declare only query")
		}
		switch address.Operation {
		case "identity-request", "program-dump-request", "edit-buffer-dump-request":
			return nil
		default:
			return fmt.Errorf("unsupported Take 5 operation %q", address.Operation)
		}
	}
	if action.Binding.Protocol != "novation-sysex" || deviceID != "novation.circuit-tracks" {
		return wireError(ErrUnsupportedBinding, "unsupported action protocol %q for device %q", action.Binding.Protocol, deviceID)
	}
	var address circuitTracksAddress
	if err := decodeStrict(action.Binding.Address, &address); err != nil {
		return fmt.Errorf("Circuit Tracks address: %w", err)
	}
	switch address.Operation {
	case "patch-dump-request":
		if address.PayloadBytes != nil || !hasOnlyOperation(action.Operations, profile.Query) {
			return errors.New("patch-dump-request must declare only query and no payloadBytes")
		}
	case "replace-current-patch":
		if !hasOnlyOperation(action.Operations, profile.SetVolatile) {
			return errors.New("replace-current-patch must declare only set-volatile")
		}
		if err := requirePayloadBytes(address.PayloadBytes); err != nil {
			return err
		}
	case "replace-patch":
		if !hasOnlyOperation(action.Operations, profile.WritePersistent) {
			return errors.New("replace-patch must declare only write-persistent")
		}
		if err := requirePayloadBytes(address.PayloadBytes); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported Circuit Tracks operation %q", address.Operation)
	}
	return nil
}

func bindingValidationError(kind, id string, err error) error {
	code := ErrInvalidAddress
	var wireErr *Error
	if errors.As(err, &wireErr) {
		code = wireErr.Code
	}
	return wireError(code, "%s %q: %v", kind, id, err)
}

func validateChannelBinding(address channelAddress, validate func(int) error) error {
	if address.Channel != nil && len(address.Channels) != 0 {
		return errors.New("binding must define channel or channels, not both")
	}
	if address.Channel != nil {
		return validate(*address.Channel)
	}
	if len(address.Channels) == 0 {
		return errors.New("binding requires channel or channels")
	}
	for selector, channel := range address.Channels {
		if selector == "" {
			return errors.New("channel selector cannot be empty")
		}
		if err := validate(channel); err != nil {
			return fmt.Errorf("channel selector %q: %w", selector, err)
		}
	}
	return nil
}

func hasOnlyOperation(operations []profile.Operation, wanted profile.Operation) bool {
	return len(operations) == 1 && operations[0] == wanted
}

func cloneProfile(p *profile.Profile) (*profile.Profile, error) {
	if p == nil {
		return nil, errors.New("profile is required")
	}
	document, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode profile: %w", err)
	}
	cloned, err := profile.Decode(bytes.NewReader(document))
	if err != nil {
		return nil, err
	}
	return cloned, nil
}

func validateOutboundTransport(p *profile.Profile, binding profile.Binding) error {
	for _, transport := range p.Transports {
		if transport.ID != binding.Transport {
			continue
		}
		if transport.Direction != "output" && transport.Direction != "duplex" {
			return wireError(ErrUnsupportedBinding, "transport %q is %q and cannot send an outbound frame", transport.ID, transport.Direction)
		}
		return nil
	}
	return wireError(ErrUnsupportedBinding, "binding references unknown transport %q", binding.Transport)
}

func encode(p *profile.Profile, semantic runtime.Plan, request runtime.Request) ([]Frame, error) {
	switch semantic.Target.Binding.Protocol {
	case "midi-cc":
		property, err := resolvedProperty(p, semantic.Target.ID)
		if err != nil {
			return nil, err
		}
		return encodeControlChange(property, semantic.Target.Binding, request)
	case "midi-nrpn":
		property, err := resolvedProperty(p, semantic.Target.ID)
		if err != nil {
			return nil, err
		}
		return encodeNRPN(property, semantic.Target.Binding, request)
	case "novation-sysex":
		if p.ID != "novation.circuit-tracks" {
			return nil, wireError(ErrUnsupportedBinding, "novation-sysex binding is not registered for device %q", p.ID)
		}
		return encodeCircuitTracks(semantic, request)
	case "sequential-take5-sysex":
		if p.ID != "sequential.take-5" {
			return nil, wireError(ErrUnsupportedBinding, "sequential-take5-sysex binding is not registered for device %q", p.ID)
		}
		return encodeTake5(semantic, request)
	case "yamaha-m-sysex":
		if !isYamahaMProfile(p.ID) {
			return nil, wireError(ErrUnsupportedBinding, "yamaha-m-sysex binding is not registered for device %q", p.ID)
		}
		return encodeYamahaM(semantic, request)
	default:
		return nil, wireError(ErrUnsupportedBinding, "unsupported binding protocol %q", semantic.Target.Binding.Protocol)
	}
}

type yamahaMAddress struct {
	Operation string `json:"operation"`
}

type yamahaMPerformanceNamePayload struct {
	DeviceNumber *int `json:"deviceNumber"`
}

func isYamahaMProfile(deviceID string) bool {
	return deviceID == "yamaha.montage-m" || deviceID == "yamaha.modx-m"
}

func encodeYamahaM(semantic runtime.Plan, request runtime.Request) ([]Frame, error) {
	if request.Operation != profile.Query {
		return nil, wireError(ErrUnsupportedBinding, "Yamaha M SysEx currently supports only %q", profile.Query)
	}
	var address yamahaMAddress
	if err := decodeStrict(semantic.Target.Binding.Address, &address); err != nil {
		return nil, wireError(ErrInvalidAddress, "Yamaha M address: %v", err)
	}
	var (
		message     []byte
		description string
		err         error
	)
	switch address.Operation {
	case "identity-request":
		if err := requireEmptyObjectPayload(request.Payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "Yamaha M identity payload: %v", err)
		}
		message = yamaham.IdentityRequest()
		description = "request Yamaha M workstation identity"
	case "performance-name-request":
		var payload yamahaMPerformanceNamePayload
		if err := decodeStrict(request.Payload, &payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "Yamaha M Performance-name payload: %v", err)
		}
		if payload.DeviceNumber == nil || *payload.DeviceNumber < 0 || *payload.DeviceNumber > 15 {
			return nil, wireError(ErrInvalidPayload, "Yamaha M Performance-name payload requires deviceNumber in 0..15")
		}
		message, err = yamaham.PerformanceNameRequest(uint8(*payload.DeviceNumber))
		description = "request current Yamaha M Performance name"
	case "performance-bulk-request":
		var payload yamahaMPerformanceNamePayload
		if err := decodeStrict(request.Payload, &payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "Yamaha M Performance-bulk payload: %v", err)
		}
		if payload.DeviceNumber == nil || *payload.DeviceNumber != 0 {
			return nil, wireError(ErrInvalidPayload, "Yamaha M Performance-bulk payload requires deviceNumber 0 until nonzero checksum behavior is physically verified")
		}
		message, err = yamaham.PerformanceEditBufferDumpRequest(0)
		description = "request current Yamaha M Performance edit-buffer bulk dump"
	default:
		return nil, wireError(ErrInvalidAddress, "unsupported Yamaha M operation %q", address.Operation)
	}
	if err != nil {
		return nil, wireError(ErrEncoding, "encode Yamaha M SysEx: %v", err)
	}
	return []Frame{newFrame(semantic.Target.Binding, "yamaha.m.sysex", message, 0, description)}, nil
}

type take5Address struct {
	Operation string `json:"operation"`
}

type take5IdentityPayload struct {
	DeviceID *int `json:"deviceId"`
}

type take5ProgramPayload struct {
	Bank    *int `json:"bank"`
	Program *int `json:"program"`
}

func encodeTake5(semantic runtime.Plan, request runtime.Request) ([]Frame, error) {
	if request.Operation != profile.Query {
		return nil, wireError(ErrUnsupportedBinding, "Take 5 SysEx currently supports only %q", profile.Query)
	}
	var address take5Address
	if err := decodeStrict(semantic.Target.Binding.Address, &address); err != nil {
		return nil, wireError(ErrInvalidAddress, "Take 5 address: %v", err)
	}
	var message []byte
	var err error
	var description string
	switch address.Operation {
	case "identity-request":
		var payload take5IdentityPayload
		if err := decodeStrict(request.Payload, &payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "Take 5 identity payload: %v", err)
		}
		if payload.DeviceID == nil || *payload.DeviceID < 0 || *payload.DeviceID > 0x7f {
			return nil, wireError(ErrInvalidPayload, "Take 5 identity payload requires deviceId in 0..127")
		}
		message, err = take5.InquiryRequest(uint8(*payload.DeviceID))
		description = "request Sequential Take 5 identity"
	case "program-dump-request":
		var payload take5ProgramPayload
		if err := decodeStrict(request.Payload, &payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "Take 5 program request payload: %v", err)
		}
		if payload.Bank == nil || payload.Program == nil || *payload.Bank < 0 || *payload.Bank > 7 || *payload.Program < 0 || *payload.Program > 127 {
			return nil, wireError(ErrInvalidPayload, "Take 5 program request requires bank 0..7 and program 0..127")
		}
		message, err = take5.ProgramDumpRequest(take5.ProgramAddress{Bank: uint8(*payload.Bank), Program: uint8(*payload.Program)})
		description = "request Sequential Take 5 program dump"
	case "edit-buffer-dump-request":
		if err := requireEmptyObjectPayload(request.Payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "Take 5 edit-buffer request payload: %v", err)
		}
		message = take5.EditBufferDumpRequest()
		description = "request Sequential Take 5 edit buffer"
	default:
		return nil, wireError(ErrInvalidAddress, "unsupported Take 5 operation %q", address.Operation)
	}
	if err != nil {
		return nil, wireError(ErrEncoding, "encode Take 5 SysEx: %v", err)
	}
	return []Frame{newFrame(semantic.Target.Binding, "sequential.take-5.sysex", message, 0, description)}, nil
}

func requireEmptyObjectPayload(payload json.RawMessage) error {
	if len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	var empty map[string]json.RawMessage
	if err := decodeStrict(payload, &empty); err != nil {
		return err
	}
	if empty == nil || len(empty) != 0 {
		return errors.New("payload must be an empty object or omitted")
	}
	return nil
}

type valuePayload struct {
	Selector string `json:"selector,omitempty"`
	Value    *int   `json:"value"`
}

type channelAddress struct {
	Channel  *int           `json:"channel,omitempty"`
	Channels map[string]int `json:"channels,omitempty"`
}

type controlChangeAddress struct {
	CC       *int           `json:"cc"`
	Channel  *int           `json:"channel,omitempty"`
	Channels map[string]int `json:"channels,omitempty"`
}

func encodeControlChange(property profile.Property, binding profile.Binding, request runtime.Request) ([]Frame, error) {
	if request.Operation != profile.SetVolatile {
		return nil, wireError(ErrUnsupportedBinding, "midi-cc currently supports only %q", profile.SetVolatile)
	}
	var address controlChangeAddress
	if err := decodeStrict(binding.Address, &address); err != nil {
		return nil, wireError(ErrInvalidAddress, "midi-cc address: %v", err)
	}
	if address.CC == nil {
		return nil, wireError(ErrInvalidAddress, "midi-cc address requires cc")
	}
	var payload valuePayload
	if err := decodeStrict(request.Payload, &payload); err != nil {
		return nil, wireError(ErrInvalidPayload, "midi-cc payload: %v", err)
	}
	if payload.Value == nil {
		return nil, wireError(ErrInvalidPayload, "midi-cc payload requires value")
	}
	if err := validatePropertyValue(property.Value, *payload.Value); err != nil {
		return nil, err
	}
	channel, err := resolveChannel(channelAddress{Channel: address.Channel, Channels: address.Channels}, payload.Selector)
	if err != nil {
		return nil, err
	}
	message, err := protocol.ControlChange(channel, *address.CC, *payload.Value)
	if err != nil {
		return nil, wireError(ErrEncoding, "encode MIDI control change: %v", err)
	}
	return []Frame{newFrame(binding, "midi1.cc", message, 0, "set "+property.ID)}, nil
}

type nrpnAddress struct {
	Parameter *int           `json:"parameter"`
	Channel   *int           `json:"channel,omitempty"`
	Channels  map[string]int `json:"channels,omitempty"`
}

func encodeNRPN(property profile.Property, binding profile.Binding, request runtime.Request) ([]Frame, error) {
	if request.Operation != profile.SetVolatile {
		return nil, wireError(ErrUnsupportedBinding, "midi-nrpn currently supports only %q", profile.SetVolatile)
	}
	var address nrpnAddress
	if err := decodeStrict(binding.Address, &address); err != nil {
		return nil, wireError(ErrInvalidAddress, "midi-nrpn address: %v", err)
	}
	if address.Parameter == nil {
		return nil, wireError(ErrInvalidAddress, "midi-nrpn address requires parameter")
	}
	var payload valuePayload
	if err := decodeStrict(request.Payload, &payload); err != nil {
		return nil, wireError(ErrInvalidPayload, "midi-nrpn payload: %v", err)
	}
	if payload.Value == nil {
		return nil, wireError(ErrInvalidPayload, "midi-nrpn payload requires value")
	}
	if err := validatePropertyValue(property.Value, *payload.Value); err != nil {
		return nil, err
	}
	channel, err := resolveChannel(channelAddress{Channel: address.Channel, Channels: address.Channels}, payload.Selector)
	if err != nil {
		return nil, err
	}
	messages, err := protocol.NRPNMessages(channel, *address.Parameter, *payload.Value)
	if err != nil {
		return nil, wireError(ErrEncoding, "encode MIDI NRPN: %v", err)
	}
	descriptions := [...]string{
		"select NRPN parameter MSB for " + property.ID,
		"select NRPN parameter LSB for " + property.ID,
		"set NRPN data MSB for " + property.ID,
		"set NRPN data LSB for " + property.ID,
	}
	frames := make([]Frame, 0, len(messages))
	for index := range messages {
		frames = append(frames, newFrame(binding, "midi1.nrpn", messages[index][:], 0, descriptions[index]))
	}
	return frames, nil
}

type circuitTracksAddress struct {
	Operation    string `json:"operation"`
	PayloadBytes *int   `json:"payloadBytes,omitempty"`
}

type circuitPartPayload struct {
	Part string `json:"part"`
}

type circuitReplaceCurrentPayload struct {
	Part  string `json:"part"`
	Patch []byte `json:"patch"`
}

type circuitReplaceStoredPayload struct {
	Slot  *int   `json:"slot"`
	Patch []byte `json:"patch"`
}

func encodeCircuitTracks(semantic runtime.Plan, request runtime.Request) ([]Frame, error) {
	var address circuitTracksAddress
	if err := decodeStrict(semantic.Target.Binding.Address, &address); err != nil {
		return nil, wireError(ErrInvalidAddress, "Circuit Tracks address: %v", err)
	}

	var (
		message     []byte
		description string
		err         error
	)
	switch address.Operation {
	case "patch-dump-request":
		if request.Operation != profile.Query {
			return nil, wireError(ErrUnsupportedBinding, "patch-dump-request requires %q", profile.Query)
		}
		var payload circuitPartPayload
		if err := decodeStrict(request.Payload, &payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "patch-dump-request payload: %v", err)
		}
		part, partErr := parseCircuitPart(payload.Part)
		if partErr != nil {
			return nil, partErr
		}
		message, err = circuittracks.CurrentPatchRequest(part)
		description = "request current Circuit Tracks patch for " + payload.Part
	case "replace-current-patch":
		if request.Operation != profile.SetVolatile {
			return nil, wireError(ErrUnsupportedBinding, "replace-current-patch requires %q", profile.SetVolatile)
		}
		if err := requirePayloadBytes(address.PayloadBytes); err != nil {
			return nil, err
		}
		var payload circuitReplaceCurrentPayload
		if err := decodeStrict(request.Payload, &payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "replace-current-patch payload: %v", err)
		}
		part, partErr := parseCircuitPart(payload.Part)
		if partErr != nil {
			return nil, partErr
		}
		message, err = circuittracks.EncodeReplaceCurrentPatch(part, payload.Patch)
		description = "replace current Circuit Tracks patch for " + payload.Part
	case "replace-patch":
		if request.Operation != profile.WritePersistent {
			return nil, wireError(ErrUnsupportedBinding, "replace-patch requires %q", profile.WritePersistent)
		}
		if err := requirePayloadBytes(address.PayloadBytes); err != nil {
			return nil, err
		}
		var payload circuitReplaceStoredPayload
		if err := decodeStrict(request.Payload, &payload); err != nil {
			return nil, wireError(ErrInvalidPayload, "replace-patch payload: %v", err)
		}
		if payload.Slot == nil {
			return nil, wireError(ErrInvalidPayload, "replace-patch payload requires slot")
		}
		message, err = circuittracks.EncodeReplaceStoredPatch(*payload.Slot, payload.Patch)
		description = fmt.Sprintf("replace persistent Circuit Tracks patch slot %d", *payload.Slot)
	default:
		return nil, wireError(ErrUnsupportedBinding, "unsupported Circuit Tracks operation %q", address.Operation)
	}
	if err != nil {
		return nil, wireError(ErrEncoding, "%v", err)
	}

	delay := int(circuittracks.MinimumInterMessageSpacing.Milliseconds())
	return []Frame{newFrame(semantic.Target.Binding, "novation.circuit-tracks.sysex", message, delay, description)}, nil
}

func requirePayloadBytes(value *int) error {
	if value == nil || *value != circuittracks.PatchSize {
		return wireError(ErrInvalidAddress, "Circuit Tracks replacement address must declare payloadBytes=%d", circuittracks.PatchSize)
	}
	return nil
}

func parseCircuitPart(value string) (circuittracks.SynthPart, error) {
	switch value {
	case "synth1":
		return circuittracks.Synth1, nil
	case "synth2":
		return circuittracks.Synth2, nil
	default:
		return 0, wireError(ErrInvalidPayload, "Circuit Tracks part must be synth1 or synth2, got %q", value)
	}
}

func resolveChannel(address channelAddress, selector string) (int, error) {
	if address.Channel != nil && len(address.Channels) != 0 {
		return 0, wireError(ErrInvalidAddress, "binding must define channel or channels, not both")
	}
	if address.Channel != nil {
		if selector != "" {
			return 0, wireError(ErrInvalidPayload, "selector is not allowed for a fixed-channel binding")
		}
		return *address.Channel, nil
	}
	if len(address.Channels) == 0 {
		return 0, wireError(ErrInvalidAddress, "binding requires channel or channels")
	}
	if selector == "" {
		return 0, wireError(ErrInvalidPayload, "payload selector is required for a multi-channel binding")
	}
	channel, exists := address.Channels[selector]
	if !exists {
		return 0, wireError(ErrInvalidPayload, "unknown channel selector %q", selector)
	}
	return channel, nil
}

func resolvedProperty(p *profile.Profile, id string) (profile.Property, error) {
	var matches []profile.Property
	for _, property := range p.Properties {
		if property.ID == id {
			matches = append(matches, property)
		}
	}
	if len(matches) != 1 {
		return profile.Property{}, wireError(ErrUnsupportedBinding, "expected one resolved property %q, got %d", id, len(matches))
	}
	return matches[0], nil
}

func validatePropertyValue(schema profile.ValueSchema, value int) error {
	if schema.Type != "integer" && schema.Type != "enum" {
		return wireError(ErrInvalidPayload, "integer MIDI binding cannot encode value type %q", schema.Type)
	}
	if schema.Minimum != nil && float64(value) < *schema.Minimum {
		return wireError(ErrValueOutOfRange, "value %d is below profile minimum %v", value, *schema.Minimum)
	}
	if schema.Maximum != nil && float64(value) > *schema.Maximum {
		return wireError(ErrValueOutOfRange, "value %d exceeds profile maximum %v", value, *schema.Maximum)
	}
	if schema.Type == "enum" && len(schema.Enum) > 0 {
		for _, candidate := range schema.Enum {
			if numericEqual(candidate.Value, value) {
				return nil
			}
		}
		return wireError(ErrValueOutOfRange, "value %d is not declared by the profile enum", value)
	}
	return nil
}

func numericEqual(candidate any, value int) bool {
	switch typed := candidate.(type) {
	case int:
		return typed == value
	case int64:
		return typed == int64(value)
	case float64:
		return !math.IsNaN(typed) && typed == float64(value)
	case json.Number:
		parsed, err := typed.Int64()
		return err == nil && parsed == int64(value)
	default:
		return false
	}
}

func decodeStrict(raw json.RawMessage, destination any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("JSON value is required")
	}
	if err := strictjson.Validate(raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("more than one JSON value")
		}
		return err
	}
	return nil
}

func newFrame(binding profile.Binding, protocolName string, message []byte, delay int, description string) Frame {
	values := make([]int, len(message))
	for index, value := range message {
		values[index] = int(value)
	}
	return Frame{
		Phase:                         "execute",
		Transport:                     binding.Transport,
		Protocol:                      protocolName,
		Bytes:                         values,
		MinimumDelayAfterMilliseconds: delay,
		Description:                   description,
	}
}

func wireError(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func matchError(code, format string, args ...any) *MatchError {
	return &MatchError{Code: code, Message: fmt.Sprintf(format, args...)}
}
