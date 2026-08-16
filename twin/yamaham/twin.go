// Package yamaham provides a deterministic read-only twin for the Yamaha M
// identity and current Performance-name queries implemented by Dave.
package yamaham

import (
	"errors"
	"fmt"
	"sort"

	codec "github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/trace"
)

type Twin struct {
	model               codec.Model
	versionOffsetTenths uint8
	deviceNumber        uint8
	performanceName     [codec.PerformanceNameSize]byte
	performanceBlocks   map[codec.Address][]byte
}

// New creates a twin from exact documented identity and name fields.
func New(model codec.Model, versionOffsetTenths, deviceNumber uint8, performanceName []byte) (*Twin, error) {
	if _, err := codec.EncodeIdentityReply(codec.IdentityReply{Model: model, VersionOffsetTenths: versionOffsetTenths}); err != nil {
		return nil, fmt.Errorf("initial Yamaha M identity: %w", err)
	}
	if _, err := codec.PerformanceNameRequest(deviceNumber); err != nil {
		return nil, err
	}
	if err := codec.ValidatePerformanceName(performanceName); err != nil {
		return nil, fmt.Errorf("initial Yamaha M Performance name: %w", err)
	}
	twin := &Twin{model: model, versionOffsetTenths: versionOffsetTenths, deviceNumber: deviceNumber}
	copy(twin.performanceName[:], performanceName)
	twin.performanceBlocks = map[codec.Address][]byte{codec.CurrentPerformanceNameAddress(): append([]byte(nil), performanceName...)}
	if _, err := twin.performanceNameObservation(); err != nil {
		return nil, fmt.Errorf("initial Yamaha M Performance name: %w", err)
	}
	return twin, nil
}

// Apply responds only to the two read-only requests Dave advertises.
func (t *Twin) Apply(frame []byte) ([][]byte, error) {
	if t == nil {
		return nil, errors.New("Yamaha M twin is required")
	}
	if err := codec.DecodeIdentityRequest(frame); err == nil {
		response, encodeErr := codec.EncodeIdentityReply(codec.IdentityReply{Model: t.model, VersionOffsetTenths: t.versionOffsetTenths})
		if encodeErr != nil {
			return nil, encodeErr
		}
		return [][]byte{response}, nil
	}
	if deviceNumber, bulkErr := codec.DecodePerformanceEditBufferDumpRequest(frame); bulkErr == nil {
		if deviceNumber != t.deviceNumber {
			return nil, fmt.Errorf("Yamaha M twin accepts Performance bulk requests only for device %d", t.deviceNumber)
		}
		return t.performanceBulkObservation()
	}
	request, err := codec.DecodeParameterRequest(frame)
	if err != nil {
		return nil, fmt.Errorf("unsupported Yamaha M twin request: %w", err)
	}
	if request.DeviceNumber != t.deviceNumber || request.Address != codec.CurrentPerformanceNameAddress() {
		return nil, fmt.Errorf("Yamaha M twin accepts only Performance-name requests for device %d", t.deviceNumber)
	}
	response, err := t.performanceNameObservation()
	if err != nil {
		return nil, err
	}
	return [][]byte{response}, nil
}

// PerformanceNameRaw returns an independent copy of the exact 20-byte field.
func (t *Twin) PerformanceNameRaw() ([]byte, error) {
	if t == nil {
		return nil, errors.New("Yamaha M twin is required")
	}
	return append([]byte(nil), t.performanceName[:]...), nil
}

// PerformanceBlocks returns an independent snapshot of the strictly decoded
// current-Performance blocks known by the twin.
func (t *Twin) PerformanceBlocks() (map[codec.Address][]byte, error) {
	if t == nil {
		return nil, errors.New("Yamaha M twin is required")
	}
	return cloneBlocks(t.performanceBlocks), nil
}

// ReplayAuthoritative updates only from validated device-to-host identity and
// current Performance-name observations on a supported MIDI trace transport.
func (t *Twin) ReplayAuthoritative(records []trace.Record) error {
	if t == nil {
		return errors.New("Yamaha M twin is required")
	}
	nextName := t.performanceName
	nextVersion := t.versionOffsetTenths
	nextBlocks := cloneBlocks(t.performanceBlocks)
	identitySeen := false
	identityTransport := ""
	identityEndpoint := ""
	identityHasEndpoint := false
	var bulkTransaction *codec.PerformanceBulkTransaction
	err := trace.Replay(records, func(record trace.Record) error {
		if record.Raw == nil || record.Raw.Direction != trace.DeviceToHost || !isMIDITraceTransport(record.Raw.Transport) {
			return nil
		}
		if isYamahaMIdentityCandidate(record.Raw.Data) {
			if bulkTransaction != nil {
				return errors.New("authoritative Yamaha M identity interrupted an incomplete Performance bulk transaction")
			}
			reply, err := codec.DecodeIdentityReply(record.Raw.Data)
			if err != nil {
				return err
			}
			if reply.Model != t.model {
				return fmt.Errorf("authoritative Yamaha M identity is %s, twin is %s", reply.Model, t.model)
			}
			endpoint, hasEndpoint := record.Metadata["endpoint"]
			if identitySeen && (record.Raw.Transport != identityTransport || hasEndpoint != identityHasEndpoint || endpoint != identityEndpoint) {
				return errors.New("authoritative Yamaha M identity records disagree on transport or endpoint")
			}
			nextVersion = reply.VersionOffsetTenths
			identitySeen = true
			identityTransport = record.Raw.Transport
			identityEndpoint = endpoint
			identityHasEndpoint = hasEndpoint
			return nil
		}
		if codec.IsPerformanceBulkRecordCandidate(record.Raw.Data) {
			if !identitySeen {
				return errors.New("authoritative Yamaha M Performance bulk data requires a preceding matching identity")
			}
			if t.deviceNumber != 0 {
				return fmt.Errorf("authoritative Yamaha M Performance bulk data is device 0, twin is device %d", t.deviceNumber)
			}
			endpoint, hasEndpoint := record.Metadata["endpoint"]
			if record.Raw.Transport != identityTransport || hasEndpoint != identityHasEndpoint || endpoint != identityEndpoint {
				return errors.New("authoritative Yamaha M Performance bulk data does not match identity transport and endpoint")
			}
			if bulkTransaction == nil {
				bulkTransaction = codec.NewPerformanceBulkTransaction()
			}
			accepted, complete, err := bulkTransaction.Consume(record.Raw.Data)
			if err != nil {
				return err
			}
			if !accepted {
				return errors.New("Yamaha M Performance bulk candidate was not accepted")
			}
			if complete {
				for address, data := range bulkTransaction.Blocks() {
					nextBlocks[address] = append([]byte(nil), data...)
					if address == codec.CurrentPerformanceNameAddress() {
						copy(nextName[:], data)
					}
				}
				bulkTransaction = nil
			}
			return nil
		}
		if !isYamahaMPerformanceNameCandidate(record.Raw.Data) {
			return nil
		}
		name, err := codec.DecodePerformanceNameObservation(record.Raw.Data, t.deviceNumber)
		if err != nil {
			return err
		}
		if !identitySeen {
			return errors.New("authoritative Yamaha M Performance name requires a preceding matching identity")
		}
		endpoint, hasEndpoint := record.Metadata["endpoint"]
		if record.Raw.Transport != identityTransport || hasEndpoint != identityHasEndpoint || endpoint != identityEndpoint {
			return errors.New("authoritative Yamaha M Performance name does not match identity transport and endpoint")
		}
		nextName = name
		return nil
	})
	if err != nil {
		return err
	}
	if bulkTransaction != nil {
		return errors.New("authoritative Yamaha M trace ended with an incomplete Performance bulk transaction")
	}
	t.performanceName = nextName
	t.versionOffsetTenths = nextVersion
	t.performanceBlocks = nextBlocks
	return nil
}

func (t *Twin) performanceBulkObservation() ([][]byte, error) {
	if t == nil {
		return nil, errors.New("Yamaha M twin is required")
	}
	addresses := make([]codec.Address, 0, len(t.performanceBlocks))
	for address := range t.performanceBlocks {
		addresses = append(addresses, address)
	}
	sort.Slice(addresses, func(i, j int) bool {
		for index := range addresses[i] {
			if addresses[i][index] != addresses[j][index] {
				return addresses[i][index] < addresses[j][index]
			}
		}
		return false
	})
	frames := make([][]byte, 0, len(addresses)+2)
	header, err := t.performanceBulkRecord(codec.CurrentPerformanceBulkHeaderAddress(), nil)
	if err != nil {
		return nil, err
	}
	frames = append(frames, header)
	for _, address := range addresses {
		frame, err := t.performanceBulkRecord(address, t.performanceBlocks[address])
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame)
	}
	footer, err := t.performanceBulkRecord(codec.CurrentPerformanceBulkFooterAddress(), nil)
	if err != nil {
		return nil, err
	}
	frames = append(frames, footer)
	return frames, nil
}

func (t *Twin) performanceBulkRecord(address codec.Address, data []byte) ([]byte, error) {
	if t.deviceNumber != 0 {
		return nil, errors.New("Yamaha M twin bulk observations require device number 0 until nonzero checksum behavior is physically verified")
	}
	wireCount := len(data) + 5
	message := []byte{0xf0, codec.ManufacturerID, 0x00, codec.GroupHigh, codec.GroupLow, byte(wireCount >> 7), byte(wireCount & 0x7f), codec.ModelID}
	message = append(message, address[:]...)
	message = append(message, data...)
	sum := int(codec.ModelID)
	for _, value := range address {
		sum += int(value)
	}
	for _, value := range data {
		sum += int(value)
	}
	message = append(message, byte(-sum)&0x7f, 0xf7)
	if _, err := codec.DecodePerformanceBulkRecord(message); err != nil {
		return nil, err
	}
	return message, nil
}

func cloneBlocks(blocks map[codec.Address][]byte) map[codec.Address][]byte {
	result := make(map[codec.Address][]byte, len(blocks))
	for address, data := range blocks {
		result[address] = append([]byte(nil), data...)
	}
	return result
}

func (t *Twin) performanceNameObservation() ([]byte, error) {
	if t == nil {
		return nil, errors.New("Yamaha M twin is required")
	}
	address := codec.CurrentPerformanceNameAddress()
	message := make([]byte, 0, 31)
	message = append(message,
		0xf0, codec.ManufacturerID, 0x10|t.deviceNumber, codec.GroupHigh, codec.GroupLow, codec.ModelID,
		address[0], address[1], address[2], address[3],
	)
	message = append(message, t.performanceName[:]...)
	message = append(message, 0xf7)
	if _, err := codec.DecodePerformanceNameObservation(message, t.deviceNumber); err != nil {
		return nil, err
	}
	return message, nil
}

func isMIDITraceTransport(transport string) bool {
	return transport == "usb-midi" || transport == "coremidi"
}

func isYamahaMIdentityCandidate(message []byte) bool {
	return len(message) >= 6 &&
		message[0] == 0xf0 && message[1] == 0x7e &&
		message[3] == 0x06 && message[4] == 0x02 &&
		message[5] == codec.ManufacturerID
}

func isYamahaMPerformanceNameCandidate(message []byte) bool {
	if len(message) < 6 ||
		message[0] != 0xf0 || message[1] != codec.ManufacturerID || message[2]&0xf0 != 0x10 ||
		message[3] != codec.GroupHigh || message[4] != codec.GroupLow || message[5] != codec.ModelID {
		return false
	}
	if len(message) < 10 {
		return true
	}
	address := codec.CurrentPerformanceNameAddress()
	for index := range address {
		if message[6+index] != address[index] {
			return false
		}
	}
	return true
}
