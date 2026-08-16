// Package catalog contains the fixed, adapter-validated read-only queries that
// may cross Dave's physical probe boundary. It does not accept raw northbound
// bytes and exposes no mutation operations.
package catalog

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/misofm/dave/device/circuittracks"
	"github.com/misofm/dave/device/take5"
	"github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/runtime"
	"github.com/misofm/dave/transport"
	"github.com/misofm/dave/wire"
)

const (
	CircuitTracksCurrentPatchSynth1 = "circuit-tracks.current-patch.synth1"
	CircuitTracksCurrentPatchSynth2 = "circuit-tracks.current-patch.synth2"
	Take5IdentityQuery              = "take5.identity"
	Take5EditBufferQuery            = "take5.edit-buffer"
	MontageMIdentityQuery           = "montage-m.identity"
	MODXMIdentityQuery              = "modx-m.identity"
	MontageMCurrentPerformanceName  = "montage-m.current-performance-name"
	MODXMCurrentPerformanceName     = "modx-m.current-performance-name"
	MontageMCurrentPerformanceBulk  = "montage-m.current-performance-bulk"
	MODXMCurrentPerformanceBulk     = "modx-m.current-performance-bulk"
)

// Read is one fixed physical catalog entry. It is either one immutable query
// or one immutable compound query; callers never receive raw northbound send
// authority.
type Read struct {
	single     transport.Query
	compound   transport.CompoundQuery
	isCompound bool
}

func (r Read) ID() string {
	if r.isCompound {
		return r.compound.ID()
	}
	return r.single.ID()
}

func (r Read) Endpoint() transport.Endpoint {
	if r.isCompound {
		return r.compound.Endpoint()
	}
	return r.single.Endpoint()
}

func (r Read) Steps() []transport.Query {
	if r.isCompound {
		return r.compound.Steps()
	}
	if !r.single.AdapterValidated() {
		return nil
	}
	return []transport.Query{r.single}
}

func (r Read) Single() (transport.Query, bool) {
	return r.single, !r.isCompound && r.single.AdapterValidated()
}

func (r Read) Compound() (transport.CompoundQuery, bool) {
	return r.compound, r.isCompound && r.compound.AdapterValidated()
}

// RegisteredRead resolves either a legacy single query or a compound query.
func RegisteredRead(profileID, queryID string, endpoint transport.Endpoint) (Read, error) {
	switch {
	case profileID == "yamaha.montage-m" && queryID == MontageMCurrentPerformanceName:
		query, err := YamahaMCurrentPerformanceName(endpoint, yamaham.FamilyMontageM)
		return Read{compound: query, isCompound: err == nil}, err
	case profileID == "yamaha.modx-m" && queryID == MODXMCurrentPerformanceName:
		query, err := YamahaMCurrentPerformanceName(endpoint, yamaham.FamilyMODXM)
		return Read{compound: query, isCompound: err == nil}, err
	case profileID == "yamaha.montage-m" && queryID == MontageMCurrentPerformanceBulk:
		query, err := YamahaMCurrentPerformanceBulk(endpoint, yamaham.FamilyMontageM)
		return Read{compound: query, isCompound: err == nil}, err
	case profileID == "yamaha.modx-m" && queryID == MODXMCurrentPerformanceBulk:
		query, err := YamahaMCurrentPerformanceBulk(endpoint, yamaham.FamilyMODXM)
		return Read{compound: query, isCompound: err == nil}, err
	default:
		query, err := Registered(profileID, queryID, endpoint)
		return Read{single: query}, err
	}
}

// Registered resolves the complete fixed query catalog used by physical
// capture and offline verification. Keeping this mapping in one package
// prevents the verifier from accepting a different byte sequence under a
// trusted query ID.
func Registered(profileID, queryID string, endpoint transport.Endpoint) (transport.Query, error) {
	switch {
	case profileID == "novation.circuit-tracks" && queryID == CircuitTracksCurrentPatchSynth1:
		return CircuitTracksCurrentPatch(endpoint, circuittracks.Synth1)
	case profileID == "novation.circuit-tracks" && queryID == CircuitTracksCurrentPatchSynth2:
		return CircuitTracksCurrentPatch(endpoint, circuittracks.Synth2)
	case profileID == "sequential.take-5" && queryID == Take5IdentityQuery:
		return Take5Identity(endpoint, 0x7f)
	case profileID == "sequential.take-5" && queryID == Take5EditBufferQuery:
		return Take5EditBuffer(endpoint)
	case profileID == "yamaha.montage-m" && queryID == MontageMIdentityQuery:
		return YamahaMIdentity(endpoint, yamaham.FamilyMontageM)
	case profileID == "yamaha.modx-m" && queryID == MODXMIdentityQuery:
		return YamahaMIdentity(endpoint, yamaham.FamilyMODXM)
	default:
		return transport.Query{}, fmt.Errorf("query %q is not registered for profile %q", queryID, profileID)
	}
}

// RegisteredForProfile proves that the exact immutable profile in use exposes
// the registered query as a duplex, read-only action and compiles it to the
// catalog's fixed bytes. A matching profile ID alone is never sufficient.
func RegisteredForProfile(p *profile.Profile, queryID string, endpoint transport.Endpoint) (transport.Query, error) {
	if p == nil {
		return transport.Query{}, errors.New("profile is required")
	}
	query, err := Registered(p.ID, queryID, endpoint)
	if err != nil {
		return transport.Query{}, err
	}
	request, err := semanticRequest(p.ID, queryID)
	if err != nil {
		return transport.Query{}, err
	}
	plan, err := wire.Build(p, request)
	if err != nil {
		return transport.Query{}, fmt.Errorf("profile does not compile registered query %q: %w", queryID, err)
	}
	if !plan.Semantic.DryRun || plan.Semantic.Executable || len(plan.Frames) != 1 || plan.Frames[0].Phase != "execute" {
		return transport.Query{}, fmt.Errorf("profile query %q did not compile to exactly one dry-run execution frame", queryID)
	}
	compiled := make([]byte, len(plan.Frames[0].Bytes))
	for index, value := range plan.Frames[0].Bytes {
		if value < 0 || value > 0xff {
			return transport.Query{}, fmt.Errorf("profile query %q compiled invalid byte %d", queryID, value)
		}
		compiled[index] = byte(value)
	}
	if !bytes.Equal(compiled, query.Bytes()) {
		return transport.Query{}, fmt.Errorf("profile query %q bytes do not match the registered recipe", queryID)
	}
	return query, nil
}

// RegisteredReadForProfile proves every child of a fixed physical read against
// the exact embedded profile. Compound reads cannot smuggle an unadvertised
// second action behind an otherwise valid identity query.
func RegisteredReadForProfile(p *profile.Profile, queryID string, endpoint transport.Endpoint) (Read, error) {
	if p == nil {
		return Read{}, errors.New("profile is required")
	}
	read, err := RegisteredRead(p.ID, queryID, endpoint)
	if err != nil {
		return Read{}, err
	}
	requests, err := semanticRequests(p.ID, queryID)
	if err != nil {
		return Read{}, err
	}
	steps := read.Steps()
	if len(steps) != len(requests) {
		return Read{}, fmt.Errorf("registered read %q has %d steps but %d semantic requests", queryID, len(steps), len(requests))
	}
	for index := range steps {
		if err := proveProfileStep(p, queryID, index, steps[index], requests[index]); err != nil {
			return Read{}, err
		}
	}
	return read, nil
}

func proveProfileStep(p *profile.Profile, queryID string, index int, query transport.Query, request runtime.Request) error {
	plan, err := wire.Build(p, request)
	if err != nil {
		return fmt.Errorf("profile does not compile registered query %q step %d: %w", queryID, index, err)
	}
	if !plan.Semantic.DryRun || plan.Semantic.Executable || len(plan.Frames) != 1 || plan.Frames[0].Phase != "execute" {
		return fmt.Errorf("profile query %q step %d did not compile to exactly one dry-run execution frame", queryID, index)
	}
	compiled := make([]byte, len(plan.Frames[0].Bytes))
	for byteIndex, value := range plan.Frames[0].Bytes {
		if value < 0 || value > 0xff {
			return fmt.Errorf("profile query %q step %d compiled invalid byte %d", queryID, index, value)
		}
		compiled[byteIndex] = byte(value)
	}
	if !bytes.Equal(compiled, query.Bytes()) {
		return fmt.Errorf("profile query %q step %d bytes do not match the registered recipe", queryID, index)
	}
	return nil
}

func semanticRequests(profileID, queryID string) ([]runtime.Request, error) {
	if queryID == MontageMCurrentPerformanceName || queryID == MODXMCurrentPerformanceName ||
		queryID == MontageMCurrentPerformanceBulk || queryID == MODXMCurrentPerformanceBulk {
		identityID := MontageMIdentityQuery
		if profileID == "yamaha.modx-m" {
			identityID = MODXMIdentityQuery
		}
		identity, err := semanticRequest(profileID, identityID)
		if err != nil {
			return nil, err
		}
		target := "synth.performance.name.request"
		if queryID == MontageMCurrentPerformanceBulk || queryID == MODXMCurrentPerformanceBulk {
			target = "synth.performance.bulk.request"
		}
		return []runtime.Request{
			identity,
			{Device: profileID, Target: target, Operation: profile.Query, Payload: []byte(`{"deviceNumber":0}`)},
		}, nil
	}
	request, err := semanticRequest(profileID, queryID)
	if err != nil {
		return nil, err
	}
	return []runtime.Request{request}, nil
}

func semanticRequest(profileID, queryID string) (runtime.Request, error) {
	request := runtime.Request{Device: profileID, Operation: profile.Query}
	switch queryID {
	case CircuitTracksCurrentPatchSynth1:
		request.Target = "synth.patch.request-current"
		request.Payload = []byte(`{"part":"synth1"}`)
	case CircuitTracksCurrentPatchSynth2:
		request.Target = "synth.patch.request-current"
		request.Payload = []byte(`{"part":"synth2"}`)
	case Take5IdentityQuery:
		request.Target = "device.identity.request"
		request.Payload = []byte(`{"deviceId":127}`)
	case Take5EditBufferQuery:
		request.Target = "synth.edit-buffer.request"
		request.Payload = []byte(`{}`)
	case MontageMIdentityQuery, MODXMIdentityQuery:
		request.Target = "device.identity.request"
		request.Payload = []byte(`{}`)
	default:
		return runtime.Request{}, fmt.Errorf("query %q has no semantic recipe", queryID)
	}
	return request, nil
}

// YamahaMIdentity requests universal identity and requires a strictly decoded
// reply from the selected current Yamaha workstation family.
func YamahaMIdentity(endpoint transport.Endpoint, family yamaham.Family) (transport.Query, error) {
	request := yamaham.IdentityRequest()
	id, err := yamahaMIdentityQueryID(family)
	if err != nil {
		return transport.Query{}, err
	}
	validator := exactReadOnlyValidator{endpoint: endpoint, request: request, validate: yamaham.DecodeIdentityRequest}
	return transport.NewAdapterValidatedCollectingQuery(validator, id, endpoint, request, func() transport.ResponseCollector {
		return &yamahaMIdentityCollector{family: family}
	})
}

type yamahaMIdentityCollector struct {
	family yamaham.Family
}

func (c *yamahaMIdentityCollector) Consume(frame transport.Frame) (bool, bool, error) {
	if c == nil {
		return false, false, errors.New("Yamaha M identity collector is required")
	}
	if !yamaham.IsIdentityReplyCandidate(frame.Data) {
		return false, false, nil
	}
	reply, err := yamaham.DecodeIdentityReply(frame.Data)
	if err != nil {
		return false, false, err
	}
	got, err := reply.Model.Family()
	if err != nil {
		return false, false, err
	}
	if got != c.family {
		return false, false, fmt.Errorf("Yamaha M identity family %q does not match requested family %q", got, c.family)
	}
	return true, true, nil
}

func yamahaMIdentityQueryID(family yamaham.Family) (string, error) {
	switch family {
	case yamaham.FamilyMontageM:
		return MontageMIdentityQuery, nil
	case yamaham.FamilyMODXM:
		return MODXMIdentityQuery, nil
	default:
		return "", fmt.Errorf("unsupported Yamaha M family %q", family)
	}
}

// YamahaMCurrentPerformanceName requires a matching family identity response
// before issuing the device-0 current Performance-name request on that same
// endpoint. The second child is intentionally absent from the standalone
// physical catalog because its reply does not identify the workstation family.
func YamahaMCurrentPerformanceName(endpoint transport.Endpoint, family yamaham.Family) (transport.CompoundQuery, error) {
	identity, err := YamahaMIdentity(endpoint, family)
	if err != nil {
		return transport.CompoundQuery{}, err
	}
	request, err := yamaham.PerformanceNameRequest(0)
	if err != nil {
		return transport.CompoundQuery{}, err
	}
	logicalID := MontageMCurrentPerformanceName
	stepID := "montage-m.performance-name.step"
	if family == yamaham.FamilyMODXM {
		logicalID = MODXMCurrentPerformanceName
		stepID = "modx-m.performance-name.step"
	}
	validator := exactReadOnlyValidator{endpoint: endpoint, request: request, validate: func(frame []byte) error {
		decoded, err := yamaham.DecodeParameterRequest(frame)
		if err != nil {
			return err
		}
		if decoded.DeviceNumber != 0 || decoded.Address != yamaham.CurrentPerformanceNameAddress() {
			return errors.New("not the device-0 Yamaha M current Performance-name request")
		}
		return nil
	}}
	name, err := transport.NewAdapterValidatedCollectingQuery(validator, stepID, endpoint, request, func() transport.ResponseCollector {
		return &yamahaMPerformanceNameCollector{deviceNumber: 0}
	})
	if err != nil {
		return transport.CompoundQuery{}, err
	}
	return transport.NewCompoundQuery(logicalID, identity, name)
}

type yamahaMPerformanceNameCollector struct {
	deviceNumber uint8
}

func (c *yamahaMPerformanceNameCollector) Consume(frame transport.Frame) (bool, bool, error) {
	if c == nil {
		return false, false, errors.New("Yamaha M Performance-name collector is required")
	}
	if !yamaham.IsPerformanceNameObservationCandidate(frame.Data) {
		return false, false, nil
	}
	if _, err := yamaham.DecodePerformanceNameObservation(frame.Data, c.deviceNumber); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// YamahaMCurrentPerformanceBulk requires family identity before issuing the
// device-0 outer Performance bulk-header request. Its collector accepts the
// documented unordered strict subset and completes only on the outer footer.
func YamahaMCurrentPerformanceBulk(endpoint transport.Endpoint, family yamaham.Family) (transport.CompoundQuery, error) {
	identity, err := YamahaMIdentity(endpoint, family)
	if err != nil {
		return transport.CompoundQuery{}, err
	}
	request, err := yamaham.PerformanceEditBufferDumpRequest(0)
	if err != nil {
		return transport.CompoundQuery{}, err
	}
	logicalID := MontageMCurrentPerformanceBulk
	stepID := "montage-m.performance-bulk.step"
	if family == yamaham.FamilyMODXM {
		logicalID = MODXMCurrentPerformanceBulk
		stepID = "modx-m.performance-bulk.step"
	}
	validator := exactReadOnlyValidator{endpoint: endpoint, request: request, validate: func(frame []byte) error {
		deviceNumber, err := yamaham.DecodePerformanceEditBufferDumpRequest(frame)
		if err != nil {
			return err
		}
		if deviceNumber != 0 {
			return errors.New("Yamaha M physical Performance bulk capture requires device number 0")
		}
		return nil
	}}
	bulk, err := transport.NewAdapterValidatedCollectingQuery(validator, stepID, endpoint, request, func() transport.ResponseCollector {
		return &yamahaMPerformanceBulkCollector{transaction: yamaham.NewPerformanceBulkTransaction()}
	})
	if err != nil {
		return transport.CompoundQuery{}, err
	}
	return transport.NewCompoundQuery(logicalID, identity, bulk)
}

type yamahaMPerformanceBulkCollector struct {
	transaction *yamaham.PerformanceBulkTransaction
}

func (c *yamahaMPerformanceBulkCollector) Consume(frame transport.Frame) (bool, bool, error) {
	if c == nil || c.transaction == nil {
		return false, false, errors.New("Yamaha M Performance bulk collector is not initialized")
	}
	return c.transaction.Consume(frame.Data)
}

// CircuitTracksCurrentPatch requests and matches the documented current
// 340-byte edit-buffer frame for exactly one synth part.
func CircuitTracksCurrentPatch(endpoint transport.Endpoint, part circuittracks.SynthPart) (transport.Query, error) {
	request, err := circuittracks.CurrentPatchRequest(part)
	if err != nil {
		return transport.Query{}, err
	}
	id := CircuitTracksCurrentPatchSynth1
	if part == circuittracks.Synth2 {
		id = CircuitTracksCurrentPatchSynth2
	}
	validator := exactReadOnlyValidator{endpoint: endpoint, request: request, validate: func(frame []byte) error {
		message, err := circuittracks.DecodePatchMessage(frame)
		if err != nil {
			return err
		}
		if message.Kind != circuittracks.CurrentPatchDumpRequest || message.Part != part {
			return errors.New("not the selected Circuit Tracks current-patch request")
		}
		return nil
	}}
	return transport.NewAdapterValidatedQuery(validator, id, endpoint, request, func(frame transport.Frame) error {
		message, err := circuittracks.DecodePatchMessage(frame.Data)
		if err != nil {
			return err
		}
		if message.Kind != circuittracks.ReplaceCurrentPatch || message.Part != part {
			return errors.New("not the selected Circuit Tracks current-patch response")
		}
		return nil
	})
}

// Take5Identity requests universal identity. Broadcast requests accept any
// strictly decoded Take 5 device ID; directed requests require the same ID.
func Take5Identity(endpoint transport.Endpoint, deviceID uint8) (transport.Query, error) {
	request, err := take5.InquiryRequest(deviceID)
	if err != nil {
		return transport.Query{}, err
	}
	validator := exactReadOnlyValidator{endpoint: endpoint, request: request, validate: func(frame []byte) error {
		got, err := take5.DecodeInquiryRequest(frame)
		if err != nil {
			return err
		}
		if got != deviceID {
			return errors.New("Take 5 identity request device ID changed")
		}
		return nil
	}}
	return transport.NewAdapterValidatedQuery(validator, Take5IdentityQuery, endpoint, request, func(frame transport.Frame) error {
		reply, err := take5.DecodeIdentityReply(frame.Data)
		if err != nil {
			return err
		}
		if deviceID != 0x7f && reply.DeviceID != deviceID {
			return fmt.Errorf("Take 5 identity device ID %d does not match directed request %d", reply.DeviceID, deviceID)
		}
		return nil
	})
}

// Take5EditBuffer requests and matches the documented current edit-buffer
// dump. It preserves the packed payload and does not infer parameter padding.
func Take5EditBuffer(endpoint transport.Endpoint) (transport.Query, error) {
	request := take5.EditBufferDumpRequest()
	validator := exactReadOnlyValidator{endpoint: endpoint, request: request, validate: func(frame []byte) error {
		message, err := take5.DecodeDumpMessage(frame)
		if err != nil {
			return err
		}
		if message.Kind != take5.RequestEditBufferDump {
			return errors.New("not a Take 5 edit-buffer request")
		}
		return nil
	}}
	return transport.NewAdapterValidatedQuery(validator, Take5EditBufferQuery, endpoint, request, func(frame transport.Frame) error {
		message, err := take5.DecodeDumpMessage(frame.Data)
		if err != nil {
			return err
		}
		if message.Kind != take5.EditBufferDataDump {
			return errors.New("not a Take 5 edit-buffer response")
		}
		return nil
	})
}

type exactReadOnlyValidator struct {
	endpoint transport.Endpoint
	request  []byte
	validate func([]byte) error
}

func (v exactReadOnlyValidator) ValidateReadOnlyQuery(endpoint transport.Endpoint, data []byte) error {
	if endpoint != v.endpoint {
		return errors.New("query endpoint changed")
	}
	if !bytes.Equal(data, v.request) {
		return errors.New("query bytes changed")
	}
	if v.validate == nil {
		return errors.New("query validator is missing")
	}
	return v.validate(data)
}
