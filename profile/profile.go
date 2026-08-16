// Package profile defines the portable semantic description of a music device.
package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"unicode"
	"unicode/utf8"

	"github.com/misofm/dave/internal/strictjson"
)

const SchemaV0Alpha1 = "urn:dave:device-profile:v0alpha1"

// Decode limits untrusted profile input before JSON allocation. Profiles are
// data, not an unbounded transport for binary assets.
const (
	// The bounds are intentionally generous enough for workstation profiles
	// with thousands of addressable parameters while still capping untrusted
	// allocations and validation work.
	MaxDocumentBytes   = 16 << 20
	MaxCollectionItems = 65_536
	MaxTextCharacters  = 8192
	MaxAddressBytes    = 64 << 10
)

var identifierPattern = regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*$`)

type Profile struct {
	Schema       string       `json:"schema"`
	ID           string       `json:"id"`
	Manufacturer string       `json:"manufacturer"`
	Model        string       `json:"model"`
	Family       string       `json:"family,omitempty"`
	Coverage     Coverage     `json:"coverage"`
	Transports   []Transport  `json:"transports"`
	StateScopes  []StateScope `json:"stateScopes"`
	Properties   []Property   `json:"properties,omitempty"`
	Actions      []Action     `json:"actions,omitempty"`
	Events       []Event      `json:"events,omitempty"`
	Constraints  []Constraint `json:"constraints,omitempty"`
}

type Coverage struct {
	Level      string   `json:"level"`
	Confidence string   `json:"confidence"`
	Claims     []string `json:"claims,omitempty"`
	Exclusions []string `json:"exclusions,omitempty"`
	Sources    []Source `json:"sources"`
}

type Source struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Kind  string `json:"kind"`
}

type Transport struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Direction   string `json:"direction"`
	Description string `json:"description,omitempty"`
}

type StateScope struct {
	ID          string      `json:"id"`
	Class       string      `json:"class"`
	Authority   string      `json:"authority"`
	Operations  []Operation `json:"operations"`
	Description string      `json:"description,omitempty"`
}

type Operation string

const (
	Observe         Operation = "observe"
	Query           Operation = "query"
	SetVolatile     Operation = "set-volatile"
	WritePersistent Operation = "write-persistent"
	Subscribe       Operation = "subscribe"
	Verify          Operation = "verify"
	Enumerate       Operation = "enumerate"
	Backup          Operation = "backup"
	Restore         Operation = "restore"
)

type Property struct {
	ID           string        `json:"id"`
	Scope        string        `json:"scope"`
	Description  string        `json:"description,omitempty"`
	Value        ValueSchema   `json:"value"`
	Operations   []Operation   `json:"operations"`
	Binding      Binding       `json:"binding"`
	Verification *Verification `json:"verification,omitempty"`
	UI           *UIHints      `json:"ui,omitempty"`
}

type ValueSchema struct {
	Type    string      `json:"type"`
	Minimum *float64    `json:"minimum,omitempty"`
	Maximum *float64    `json:"maximum,omitempty"`
	Default any         `json:"default,omitempty"`
	Unit    string      `json:"unit,omitempty"`
	Enum    []EnumValue `json:"enum,omitempty"`
}

type EnumValue struct {
	Value any    `json:"value"`
	Label string `json:"label"`
}

type Binding struct {
	Transport string          `json:"transport"`
	Protocol  string          `json:"protocol"`
	Address   json.RawMessage `json:"address,omitempty"`
}

type UIHints struct {
	Control string `json:"control,omitempty"`
	Group   string `json:"group,omitempty"`
	Order   int    `json:"order,omitempty"`
}

type Action struct {
	ID           string        `json:"id"`
	Scope        string        `json:"scope,omitempty"`
	Description  string        `json:"description,omitempty"`
	Operations   []Operation   `json:"operations"`
	Binding      Binding       `json:"binding"`
	Verification *Verification `json:"verification,omitempty"`
}

type Event struct {
	ID          string  `json:"id"`
	Scope       string  `json:"scope,omitempty"`
	Description string  `json:"description,omitempty"`
	Binding     Binding `json:"binding"`
}

type Constraint struct {
	Kind        string   `json:"kind"`
	AppliesTo   []string `json:"appliesTo,omitempty"`
	Description string   `json:"description"`
}

type verificationTarget struct {
	operations []Operation
	binding    Binding
}

// Verification identifies device evidence for a write. Target uses an
// explicit reference such as "target:patch.request-current" or
// "event:device.write-ack" so an unrelated scope capability cannot be used
// as proof that a specific mutation succeeded.
type Verification struct {
	Method      string `json:"method"`
	Target      string `json:"target"`
	Correlation string `json:"correlation,omitempty"`
	Description string `json:"description"`
}

func LoadFile(path string) (*Profile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Decode(f)
}

func Decode(r io.Reader) (*Profile, error) {
	document, err := io.ReadAll(io.LimitReader(r, MaxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(document) > MaxDocumentBytes {
		return nil, fmt.Errorf("profile exceeds maximum size of %d bytes", MaxDocumentBytes)
	}
	if err := strictjson.Validate(document); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()

	var p Profile
	if err := decoder.Decode(&p); err != nil {
		return nil, err
	}

	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("profile contains more than one JSON value")
		}
		return nil, err
	}

	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

// Clone returns a fully independent, validated profile. It uses the JSON form
// to ensure RawMessage, interface values, and all nested slices are copied.
func (p *Profile) Clone() (*Profile, error) {
	if p == nil {
		return nil, errors.New("profile is required")
	}
	document, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return Decode(bytes.NewReader(document))
}

func (p *Profile) Validate() error {
	if p.Schema != SchemaV0Alpha1 {
		return fmt.Errorf("schema must be %q", SchemaV0Alpha1)
	}
	if !identifierPattern.MatchString(p.ID) {
		return fmt.Errorf("invalid profile id %q", p.ID)
	}
	if err := validateText("manufacturer", p.Manufacturer); err != nil {
		return err
	}
	if err := validateText("model", p.Model); err != nil {
		return err
	}
	if err := validateOptionalText("family", p.Family); err != nil {
		return err
	}
	if err := p.Coverage.validate(); err != nil {
		return fmt.Errorf("coverage: %w", err)
	}
	if len(p.Transports) == 0 {
		return errors.New("at least one transport is required")
	}
	if err := validateCollectionLengths(p); err != nil {
		return err
	}
	if len(p.StateScopes) == 0 {
		return errors.New("at least one state scope is required")
	}

	transports := make(map[string]struct{}, len(p.Transports))
	transportDirections := make(map[string]string, len(p.Transports))
	for _, transport := range p.Transports {
		if !identifierPattern.MatchString(transport.ID) {
			return fmt.Errorf("invalid transport id %q", transport.ID)
		}
		if _, exists := transports[transport.ID]; exists {
			return fmt.Errorf("duplicate transport id %q", transport.ID)
		}
		transports[transport.ID] = struct{}{}
		transportDirections[transport.ID] = transport.Direction
		if transport.Kind == "" || transport.Direction == "" {
			return fmt.Errorf("transport %q requires kind and direction", transport.ID)
		}
		if !knownDirection(transport.Direction) {
			return fmt.Errorf("transport %q has unknown direction %q", transport.ID, transport.Direction)
		}
		if err := validateText("transport kind", transport.Kind); err != nil {
			return fmt.Errorf("transport %q: %w", transport.ID, err)
		}
		if err := validateOptionalText("transport description", transport.Description); err != nil {
			return fmt.Errorf("transport %q: %w", transport.ID, err)
		}
	}

	scopes := make(map[string]map[Operation]struct{}, len(p.StateScopes))
	for _, scope := range p.StateScopes {
		if !identifierPattern.MatchString(scope.ID) {
			return fmt.Errorf("invalid state scope id %q", scope.ID)
		}
		if _, exists := scopes[scope.ID]; exists {
			return fmt.Errorf("duplicate state scope id %q", scope.ID)
		}
		operations, err := validateOperations(scope.Operations)
		if err != nil {
			return fmt.Errorf("state scope %q: %w", scope.ID, err)
		}
		if scope.Class == "" || scope.Authority == "" {
			return fmt.Errorf("state scope %q requires class and authority", scope.ID)
		}
		if !knownScopeClass(scope.Class) {
			return fmt.Errorf("state scope %q has unknown class %q", scope.ID, scope.Class)
		}
		if !knownAuthority(scope.Authority) {
			return fmt.Errorf("state scope %q has unknown authority %q", scope.ID, scope.Authority)
		}
		if err := validateOptionalText("state scope description", scope.Description); err != nil {
			return fmt.Errorf("state scope %q: %w", scope.ID, err)
		}
		scopes[scope.ID] = operations
	}

	targets := make(map[string]struct{}, len(p.Properties)+len(p.Actions))
	verificationTargets := make(map[string]verificationTarget, len(p.Properties)+len(p.Actions))
	for _, property := range p.Properties {
		if !identifierPattern.MatchString(property.ID) {
			return fmt.Errorf("invalid property id %q", property.ID)
		}
		if _, exists := targets[property.ID]; exists {
			return fmt.Errorf("duplicate target id %q", property.ID)
		}
		targets[property.ID] = struct{}{}
		verificationTargets[property.ID] = verificationTarget{operations: property.Operations, binding: property.Binding}
		if err := validateMember(property.ID, property.Scope, property.Operations, property.Binding, scopes, transports); err != nil {
			return fmt.Errorf("property %q: %w", property.ID, err)
		}
		if err := property.Value.validate(); err != nil {
			return fmt.Errorf("property %q: %w", property.ID, err)
		}
		if err := validateOptionalText("property description", property.Description); err != nil {
			return fmt.Errorf("property %q: %w", property.ID, err)
		}
		if property.UI != nil {
			if err := validateOptionalText("UI control", property.UI.Control); err != nil {
				return fmt.Errorf("property %q: %w", property.ID, err)
			}
			if err := validateOptionalText("UI group", property.UI.Group); err != nil {
				return fmt.Errorf("property %q: %w", property.ID, err)
			}
		}
	}

	for _, action := range p.Actions {
		if !identifierPattern.MatchString(action.ID) {
			return fmt.Errorf("invalid action id %q", action.ID)
		}
		if _, exists := targets[action.ID]; exists {
			return fmt.Errorf("duplicate target id %q", action.ID)
		}
		targets[action.ID] = struct{}{}
		verificationTargets[action.ID] = verificationTarget{operations: action.Operations, binding: action.Binding}
		if err := validateMember(action.ID, action.Scope, action.Operations, action.Binding, scopes, transports); err != nil {
			return fmt.Errorf("action %q: %w", action.ID, err)
		}
		if err := validateOptionalText("action description", action.Description); err != nil {
			return fmt.Errorf("action %q: %w", action.ID, err)
		}
	}

	events := make(map[string]Event, len(p.Events))
	for _, event := range p.Events {
		if !identifierPattern.MatchString(event.ID) {
			return fmt.Errorf("invalid event id %q", event.ID)
		}
		if _, exists := events[event.ID]; exists {
			return fmt.Errorf("duplicate event id %q", event.ID)
		}
		events[event.ID] = event
		if event.Scope != "" {
			if _, exists := scopes[event.Scope]; !exists {
				return fmt.Errorf("event %q references unknown scope %q", event.ID, event.Scope)
			}
		}
		if err := validateBinding(event.Binding, transports); err != nil {
			return fmt.Errorf("event %q: %w", event.ID, err)
		}
		if err := validateOptionalText("event description", event.Description); err != nil {
			return fmt.Errorf("event %q: %w", event.ID, err)
		}
	}

	for _, property := range p.Properties {
		if err := validateVerification(property.Verification, targets, verificationTargets, events, transportDirections); err != nil {
			return fmt.Errorf("property %q: %w", property.ID, err)
		}
	}
	for _, action := range p.Actions {
		if err := validateVerification(action.Verification, targets, verificationTargets, events, transportDirections); err != nil {
			return fmt.Errorf("action %q: %w", action.ID, err)
		}
	}
	for _, constraint := range p.Constraints {
		if err := validateConstraint(constraint, targets, scopes); err != nil {
			return fmt.Errorf("constraint %q: %w", constraint.Kind, err)
		}
	}

	return nil
}

func (c Coverage) validate() error {
	if c.Level != "partial" && c.Level != "complete" {
		return errors.New("level must be partial or complete")
	}
	switch c.Confidence {
	case "spec-validated", "trace-validated", "hardware-validated":
	default:
		return errors.New("unknown confidence")
	}
	if len(c.Sources) == 0 {
		return errors.New("at least one source is required")
	}
	if len(c.Claims) > MaxCollectionItems || len(c.Exclusions) > MaxCollectionItems {
		return fmt.Errorf("claims and exclusions may not exceed %d items", MaxCollectionItems)
	}
	for _, claim := range c.Claims {
		if err := validateOptionalText("coverage claim", claim); err != nil {
			return err
		}
	}
	for _, exclusion := range c.Exclusions {
		if err := validateOptionalText("coverage exclusion", exclusion); err != nil {
			return err
		}
	}
	for _, source := range c.Sources {
		if source.Title == "" || source.URL == "" || source.Kind == "" {
			return errors.New("each source requires title, URL, and kind")
		}
		if _, err := url.ParseRequestURI(source.URL); err != nil {
			return fmt.Errorf("source URL %q is invalid", source.URL)
		}
		if err := validateText("source title", source.Title); err != nil {
			return err
		}
		if err := validateText("source kind", source.Kind); err != nil {
			return err
		}
	}
	return nil
}

func validateMember(id, scope string, operations []Operation, binding Binding, scopes map[string]map[Operation]struct{}, transports map[string]struct{}) error {
	scopeOperations, exists := scopes[scope]
	if !exists {
		return fmt.Errorf("references unknown scope %q", scope)
	}
	memberOperations, err := validateOperations(operations)
	if err != nil {
		return err
	}
	for operation := range memberOperations {
		if _, supported := scopeOperations[operation]; !supported {
			return fmt.Errorf("operation %q is not supported by scope %q", operation, scope)
		}
	}
	return validateBinding(binding, transports)
}

func validateOperations(operations []Operation) (map[Operation]struct{}, error) {
	if len(operations) == 0 {
		return nil, errors.New("at least one operation is required")
	}
	if len(operations) > MaxCollectionItems {
		return nil, fmt.Errorf("operations exceeds maximum of %d items", MaxCollectionItems)
	}
	result := make(map[Operation]struct{}, len(operations))
	for _, operation := range operations {
		if !knownOperation(operation) {
			return nil, fmt.Errorf("unknown operation %q", operation)
		}
		if _, exists := result[operation]; exists {
			return nil, fmt.Errorf("duplicate operation %q", operation)
		}
		result[operation] = struct{}{}
	}
	return result, nil
}

func validateBinding(binding Binding, transports map[string]struct{}) error {
	if _, exists := transports[binding.Transport]; !exists {
		return fmt.Errorf("references unknown transport %q", binding.Transport)
	}
	if err := validateText("binding protocol", binding.Protocol); err != nil {
		return err
	}
	if len(binding.Address) > MaxAddressBytes {
		return fmt.Errorf("binding address exceeds maximum size of %d bytes", MaxAddressBytes)
	}
	if len(binding.Address) > 0 && !json.Valid(binding.Address) {
		return errors.New("binding address must be valid JSON")
	}
	return nil
}

func (v ValueSchema) validate() error {
	switch v.Type {
	case "boolean", "integer", "number", "string", "enum", "bytes":
	default:
		return fmt.Errorf("unknown value type %q", v.Type)
	}
	if (v.Minimum != nil || v.Maximum != nil) && v.Type != "integer" && v.Type != "number" {
		return errors.New("minimum and maximum require an integer or number value")
	}
	if v.Minimum != nil && v.Maximum != nil && *v.Minimum > *v.Maximum {
		return errors.New("minimum exceeds maximum")
	}
	if v.Type != "enum" && len(v.Enum) > 0 {
		return errors.New("enum values require value type enum")
	}
	if v.Type == "enum" && len(v.Enum) == 0 {
		return errors.New("enum value type requires at least one enum value")
	}
	if len(v.Enum) > MaxCollectionItems {
		return fmt.Errorf("enum exceeds maximum of %d items", MaxCollectionItems)
	}
	if err := validateOptionalText("value unit", v.Unit); err != nil {
		return err
	}
	seenLabels := make(map[string]struct{}, len(v.Enum))
	seenValues := make(map[string]struct{}, len(v.Enum))
	for _, value := range v.Enum {
		if err := validateText("enum label", value.Label); err != nil {
			return err
		}
		encoded, err := json.Marshal(value.Value)
		if err != nil {
			return fmt.Errorf("enum value is not JSON encodable: %w", err)
		}
		if _, exists := seenValues[string(encoded)]; exists {
			return fmt.Errorf("duplicate enum value %s", encoded)
		}
		seenValues[string(encoded)] = struct{}{}
		if _, exists := seenLabels[value.Label]; exists {
			return fmt.Errorf("duplicate enum label %q", value.Label)
		}
		seenLabels[value.Label] = struct{}{}
	}
	return nil
}

func validateVerification(verification *Verification, targets map[string]struct{}, verificationTargets map[string]verificationTarget, events map[string]Event, directions map[string]string) error {
	if verification == nil {
		return nil
	}
	switch verification.Method {
	case "readback", "device-acknowledgement", "echo":
	default:
		return fmt.Errorf("unknown verification method %q", verification.Method)
	}
	if err := validateText("verification description", verification.Description); err != nil {
		return err
	}
	prefix, id, ok := splitReference(verification.Target)
	if !ok || (prefix != "target" && prefix != "event") {
		return errors.New("verification target must be an explicit target: or event: reference")
	}
	if prefix == "target" {
		if _, exists := targets[id]; !exists {
			return fmt.Errorf("verification references unknown target %q", id)
		}
	} else if _, exists := events[id]; !exists {
		return fmt.Errorf("verification references unknown event %q", id)
	}
	if verification.Method == "readback" && prefix != "target" {
		return errors.New("readback verification requires a target: reference")
	}
	if (verification.Method == "device-acknowledgement" || verification.Method == "echo") && prefix != "event" {
		return fmt.Errorf("%s verification requires an event: reference", verification.Method)
	}
	if !knownCorrelation(verification.Correlation) {
		if verification.Correlation == "" {
			return fmt.Errorf("%s verification requires correlation", verification.Method)
		}
		return fmt.Errorf("unknown verification correlation %q", verification.Correlation)
	}
	if prefix == "target" {
		target := verificationTargets[id]
		if verification.Method == "readback" && !supportsOperation(target.operations, Query) && !supportsOperation(target.operations, Observe) {
			return fmt.Errorf("readback target %q must support query or observe", id)
		}
		if !inputCapable(directions[target.binding.Transport]) {
			return fmt.Errorf("verification target %q uses output-only transport %q", id, target.binding.Transport)
		}
	} else {
		event := events[id]
		if !inputCapable(directions[event.Binding.Transport]) {
			return fmt.Errorf("verification event %q uses output-only transport %q", id, event.Binding.Transport)
		}
	}
	return nil
}

func validateConstraint(constraint Constraint, targets map[string]struct{}, scopes map[string]map[Operation]struct{}) error {
	if !knownConstraintKind(constraint.Kind) {
		return fmt.Errorf("unknown constraint kind %q", constraint.Kind)
	}
	if err := validateText("constraint description", constraint.Description); err != nil {
		return err
	}
	if len(constraint.AppliesTo) > MaxCollectionItems {
		return fmt.Errorf("appliesTo exceeds maximum of %d items", MaxCollectionItems)
	}
	seen := make(map[string]struct{}, len(constraint.AppliesTo))
	for _, reference := range constraint.AppliesTo {
		if err := validateText("constraint reference", reference); err != nil {
			return err
		}
		if _, exists := seen[reference]; exists {
			return fmt.Errorf("duplicate appliesTo reference %q", reference)
		}
		seen[reference] = struct{}{}
		prefix, id, explicit := splitReference(reference)
		if explicit {
			switch prefix {
			case "target":
				if _, exists := targets[id]; !exists {
					return fmt.Errorf("references unknown target %q", id)
				}
			case "scope":
				if _, exists := scopes[id]; !exists {
					return fmt.Errorf("references unknown scope %q", id)
				}
			default:
				return fmt.Errorf("unknown reference kind %q", prefix)
			}
			continue
		}
		_, target := targets[reference]
		_, scope := scopes[reference]
		if target && scope {
			return fmt.Errorf("ambiguous reference %q; use target: or scope:", reference)
		}
		if !target && !scope {
			return fmt.Errorf("references unknown target or scope %q", reference)
		}
	}
	return nil
}

func validateCollectionLengths(p *Profile) error {
	collections := []struct {
		name string
		size int
	}{
		{"transports", len(p.Transports)},
		{"stateScopes", len(p.StateScopes)},
		{"properties", len(p.Properties)},
		{"actions", len(p.Actions)},
		{"events", len(p.Events)},
		{"constraints", len(p.Constraints)},
		{"coverage sources", len(p.Coverage.Sources)},
	}
	for _, collection := range collections {
		if collection.size > MaxCollectionItems {
			return fmt.Errorf("%s exceeds maximum of %d items", collection.name, MaxCollectionItems)
		}
	}
	return nil
}

func validateOptionalText(name, value string) error {
	if value == "" {
		return nil
	}
	if utf8.RuneCountInString(value) > MaxTextCharacters {
		return fmt.Errorf("%s exceeds maximum size of %d characters", name, MaxTextCharacters)
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func validateText(name, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", name)
	}
	if utf8.RuneCountInString(value) > MaxTextCharacters {
		return fmt.Errorf("%s exceeds maximum size of %d characters", name, MaxTextCharacters)
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func splitReference(reference string) (prefix, id string, explicit bool) {
	for _, candidate := range []string{"target:", "scope:", "event:"} {
		if len(reference) > len(candidate) && reference[:len(candidate)] == candidate {
			return candidate[:len(candidate)-1], reference[len(candidate):], true
		}
	}
	return "", reference, false
}

func knownConstraintKind(kind string) bool {
	switch kind {
	case "pacing", "silent-rejection", "destructive", "safety-critical":
		return true
	default:
		return false
	}
}

// Correlation describes the evidence matcher an executor must implement for
// every verification method. Free-form labels are unsafe: they could allow a
// stale event or unrelated readback to satisfy a write.
func knownCorrelation(correlation string) bool {
	switch correlation {
	case "request-id", "payload-match", "serialized-session":
		return true
	default:
		return false
	}
}

func knownDirection(direction string) bool {
	return direction == "input" || direction == "output" || direction == "duplex"
}

func knownScopeClass(class string) bool {
	switch class {
	case "runtime", "edit-buffer", "stored-program", "bank", "global", "project", "assets", "calibration", "firmware":
		return true
	default:
		return false
	}
}

func knownAuthority(authority string) bool {
	return authority == "host-owned" || authority == "device-owned" || authority == "inferred"
}

func supportsOperation(operations []Operation, wanted Operation) bool {
	for _, operation := range operations {
		if operation == wanted {
			return true
		}
	}
	return false
}

func inputCapable(direction string) bool {
	return direction == "input" || direction == "duplex"
}

func knownOperation(operation Operation) bool {
	switch operation {
	case Observe, Query, SetVolatile, WritePersistent, Subscribe, Verify, Enumerate, Backup, Restore:
		return true
	default:
		return false
	}
}
