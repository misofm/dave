// Package yamaham implements the documented read-only Yamaha MONTAGE M and
// MODX M SysEx messages used by Dave. It performs no MIDI I/O and deliberately
// exposes no parameter-change or memory-write API.
package yamaham

import (
	"errors"
	"fmt"
)

const (
	ManufacturerID = 0x43
	GroupHigh      = 0x7f
	GroupLow       = 0x1c
	ModelID        = 0x0d

	sysexStart = 0xf0
	sysexEnd   = 0xf7

	PerformanceNameSize = 20
	maxParameterData    = 256

	MaxPerformanceBulkDataBytes   = 3004
	MaxPerformanceBulkRecordBytes = 3018
	MaxPerformanceBulkRecords     = 16384
	MaxPerformanceBulkBytes       = 32 << 20
)

// Family identifies a current Yamaha workstation family covered by the same
// M-generation SysEx envelope. Family-specific tables remain separate.
type Family string

const (
	FamilyMontageM Family = "montage-m"
	FamilyMODXM    Family = "modx-m"
)

// Model identifies the product-family bytes in Yamaha's universal identity
// reply. It is not inferred from a USB product string.
type Model uint8

const (
	MontageM6 Model = iota + 1
	MontageM7
	MontageM8X
	MODXM6
	MODXM7
	MODXM8
)

func (m Model) String() string {
	switch m {
	case MontageM6:
		return "MONTAGE M6"
	case MontageM7:
		return "MONTAGE M7"
	case MontageM8X:
		return "MONTAGE M8x"
	case MODXM6:
		return "MODX M6"
	case MODXM7:
		return "MODX M7"
	case MODXM8:
		return "MODX M8"
	default:
		return fmt.Sprintf("unknown Yamaha M model %d", m)
	}
}

// Family reports the documented family of a known model.
func (m Model) Family() (Family, error) {
	switch m {
	case MontageM6, MontageM7, MontageM8X:
		return FamilyMontageM, nil
	case MODXM6, MODXM7, MODXM8:
		return FamilyMODXM, nil
	default:
		return "", fmt.Errorf("unknown Yamaha M model %d", m)
	}
}

// Address is Yamaha's documented four-byte parameter/bulk address. Every byte
// must be 7-bit before it is placed in SysEx.
type Address [4]byte

var (
	performanceNameAddress                 = Address{0x06, 0x00, 0x00, 0x00}
	performanceEditBufferBulkHeaderAddress = Address{0x04, 0x04, 0x00, 0x00}
	performanceEditBufferBulkFooterAddress = Address{0x05, 0x04, 0x00, 0x00}
)

// CurrentPerformanceNameAddress returns the documented address by value so a
// caller cannot mutate codec-global validation state.
func CurrentPerformanceNameAddress() Address { return performanceNameAddress }

// CurrentPerformanceBulkHeaderAddress returns the documented bulk header by
// value. The physical catalog registers it only for device 0 and only after a
// matching family identity step on the same endpoint.
func CurrentPerformanceBulkHeaderAddress() Address {
	return performanceEditBufferBulkHeaderAddress
}

// CurrentPerformanceBulkFooterAddress returns the documented outer footer.
func CurrentPerformanceBulkFooterAddress() Address {
	return performanceEditBufferBulkFooterAddress
}

type PerformanceBulkRecordKind string

const (
	PerformanceBulkHeader PerformanceBulkRecordKind = "header"
	PerformanceBulkData   PerformanceBulkRecordKind = "data"
	PerformanceBulkFooter PerformanceBulkRecordKind = "footer"
)

// PerformanceBulkRecord is one validated record in a current-Performance
// edit-buffer dump. Data is always independently owned.
type PerformanceBulkRecord struct {
	DeviceNumber uint8
	Kind         PerformanceBulkRecordKind
	Address      Address
	Data         []byte
}

// PerformanceBulkTransaction collects one outer header-to-footer transaction.
// The documented receiver permits data blocks in any order and permits strict
// subsets, so completeness means a validated outer header and footer, not that
// every possible address was transmitted.
type PerformanceBulkTransaction struct {
	open     bool
	complete bool
	records  int
	bytes    int
	blocks   map[Address][]byte
}

func NewPerformanceBulkTransaction() *PerformanceBulkTransaction {
	return &PerformanceBulkTransaction{blocks: make(map[Address][]byte)}
}

// Consume ignores unrelated ambient MIDI, rejects malformed relevant frames,
// and commits one decoded record only after all bounds and state checks pass.
func (t *PerformanceBulkTransaction) Consume(message []byte) (accepted, complete bool, err error) {
	if t == nil {
		return false, false, errors.New("Yamaha M Performance bulk transaction is required")
	}
	if !IsPerformanceBulkRecordCandidate(message) {
		return false, false, nil
	}
	record, err := DecodePerformanceBulkRecord(message)
	if err != nil {
		return false, false, err
	}
	if t.complete {
		return false, false, errors.New("Yamaha M Performance bulk record arrived after outer footer")
	}
	if t.records+1 > MaxPerformanceBulkRecords || t.bytes+len(message) > MaxPerformanceBulkBytes {
		return false, false, errors.New("Yamaha M Performance bulk transaction exceeds collector bounds")
	}
	switch record.Kind {
	case PerformanceBulkHeader:
		if t.open || t.records != 0 {
			return false, false, errors.New("Yamaha M Performance bulk transaction contains a nested or repeated outer header")
		}
	case PerformanceBulkData:
		if !t.open {
			return false, false, errors.New("Yamaha M Performance bulk data arrived before outer header")
		}
		if _, duplicate := t.blocks[record.Address]; duplicate {
			return false, false, fmt.Errorf("Yamaha M Performance bulk address % X is duplicated", record.Address)
		}
	case PerformanceBulkFooter:
		if !t.open {
			return false, false, errors.New("Yamaha M Performance bulk footer arrived without an outer header")
		}
	default:
		return false, false, errors.New("Yamaha M Performance bulk record kind is invalid")
	}

	t.records++
	t.bytes += len(message)
	switch record.Kind {
	case PerformanceBulkHeader:
		t.open = true
	case PerformanceBulkData:
		t.blocks[record.Address] = append([]byte(nil), record.Data...)
	case PerformanceBulkFooter:
		t.open = false
		t.complete = true
	}
	return true, t.complete, nil
}

func (t *PerformanceBulkTransaction) Complete() bool {
	return t != nil && t.complete
}

func (t *PerformanceBulkTransaction) RecordCount() int {
	if t == nil {
		return 0
	}
	return t.records
}

func (t *PerformanceBulkTransaction) ByteCount() int {
	if t == nil {
		return 0
	}
	return t.bytes
}

// Blocks returns an independent snapshot of received data blocks. Outer
// header/footer records are not included.
func (t *PerformanceBulkTransaction) Blocks() map[Address][]byte {
	result := make(map[Address][]byte)
	if t == nil {
		return result
	}
	for address, data := range t.blocks {
		result[address] = append([]byte(nil), data...)
	}
	return result
}

// IdentityReply is the validated identity subset Dave needs. Yamaha encodes
// firmware as a raw tenths offset from 1.0; keeping the raw byte avoids making
// a stronger version-format claim than the data list.
type IdentityReply struct {
	Model               Model
	VersionOffsetTenths uint8
}

// ParameterRequest is a decoded, read-only Yamaha parameter request.
type ParameterRequest struct {
	DeviceNumber uint8
	Address      Address
}

// ParameterChange is a decoded device observation. Dave does not provide an
// encoder for this write-shaped message.
type ParameterChange struct {
	DeviceNumber uint8
	Address      Address
	Data         []byte
}

// IdentityRequest returns the universal, broadcast non-realtime identity
// request documented for Yamaha M workstations.
func IdentityRequest() []byte {
	return []byte{sysexStart, 0x7e, 0x7f, 0x06, 0x01, sysexEnd}
}

// DecodeIdentityRequest recognizes only Dave's exact broadcast request.
func DecodeIdentityRequest(message []byte) error {
	want := IdentityRequest()
	if !equalBytes(message, want) {
		return fmt.Errorf("Yamaha M identity request must be % X", want)
	}
	return nil
}

// EncodeIdentityReply exists for deterministic twins and golden tests. It is
// a device-to-host observation encoder, not a device configuration operation.
func EncodeIdentityReply(reply IdentityReply) ([]byte, error) {
	high, low, err := modelBytes(reply.Model)
	if err != nil {
		return nil, err
	}
	if reply.VersionOffsetTenths > 0x7f {
		return nil, errors.New("Yamaha M version offset must be 7-bit")
	}
	return []byte{
		sysexStart, 0x7e, 0x7f, 0x06, 0x02, ManufacturerID,
		0x00, 0x41, high, low, reply.VersionOffsetTenths, 0x00, 0x00, 0x7f, sysexEnd,
	}, nil
}

// IsIdentityReplyCandidate reports whether a frame claims the Yamaha
// universal-identity reply envelope used by the M workstations. It is
// intentionally broader than DecodeIdentityReply so a malformed or
// wrong-family Yamaha reply is rejected as relevant evidence instead of being
// mistaken for unrelated ambient MIDI traffic.
func IsIdentityReplyCandidate(message []byte) bool {
	return len(message) >= 6 && message[0] == sysexStart && message[1] == 0x7e &&
		message[3] == 0x06 && message[4] == 0x02 && message[5] == ManufacturerID
}

// DecodeIdentityReply validates the exact documented Yamaha M reply shape.
func DecodeIdentityReply(message []byte) (IdentityReply, error) {
	if len(message) != 15 {
		return IdentityReply{}, fmt.Errorf("Yamaha M identity reply must be 15 bytes, got %d", len(message))
	}
	if message[0] != sysexStart || message[14] != sysexEnd ||
		message[1] != 0x7e || message[2] != 0x7f || message[3] != 0x06 || message[4] != 0x02 ||
		message[5] != ManufacturerID || message[6] != 0x00 || message[7] != 0x41 ||
		message[11] != 0x00 || message[12] != 0x00 || message[13] != 0x7f {
		return IdentityReply{}, errors.New("not a documented Yamaha M identity reply")
	}
	if err := validate7Bit(message[1:14]); err != nil {
		return IdentityReply{}, err
	}
	model, err := modelForBytes(message[8], message[9])
	if err != nil {
		return IdentityReply{}, err
	}
	return IdentityReply{Model: model, VersionOffsetTenths: message[10]}, nil
}

// EncodeParameterRequest encodes a read-only parameter request.
func EncodeParameterRequest(deviceNumber uint8, address Address) ([]byte, error) {
	if err := validateDeviceNumber(deviceNumber); err != nil {
		return nil, err
	}
	if err := validateAddress(address); err != nil {
		return nil, err
	}
	return []byte{
		sysexStart, ManufacturerID, 0x30 | deviceNumber, GroupHigh, GroupLow, ModelID,
		address[0], address[1], address[2], address[3], sysexEnd,
	}, nil
}

// DecodeParameterRequest accepts only the exact request envelope.
func DecodeParameterRequest(message []byte) (ParameterRequest, error) {
	if len(message) != 11 {
		return ParameterRequest{}, fmt.Errorf("Yamaha M parameter request must be 11 bytes, got %d", len(message))
	}
	if message[0] != sysexStart || message[10] != sysexEnd ||
		message[1] != ManufacturerID || message[2]&0xf0 != 0x30 ||
		message[3] != GroupHigh || message[4] != GroupLow || message[5] != ModelID {
		return ParameterRequest{}, errors.New("not a documented Yamaha M parameter request")
	}
	if err := validate7Bit(message[1:10]); err != nil {
		return ParameterRequest{}, err
	}
	request := ParameterRequest{DeviceNumber: message[2] & 0x0f}
	copy(request.Address[:], message[6:10])
	return request, nil
}

// PerformanceNameRequest asks for the current Performance's documented
// 20-byte name parameter. The response fits one MIDI SysEx frame.
func PerformanceNameRequest(deviceNumber uint8) ([]byte, error) {
	return EncodeParameterRequest(deviceNumber, performanceNameAddress)
}

// IsPerformanceNameObservationCandidate reports whether a frame claims the
// Yamaha M parameter-change envelope at the current Performance-name address.
// It is broader than DecodePerformanceNameObservation so malformed relevant
// evidence is rejected rather than treated as unrelated MIDI traffic.
func IsPerformanceNameObservationCandidate(message []byte) bool {
	if len(message) < 10 || message[0] != sysexStart || message[1] != ManufacturerID ||
		message[2]&0xf0 != 0x10 || message[3] != GroupHigh || message[4] != GroupLow || message[5] != ModelID {
		return false
	}
	var address Address
	copy(address[:], message[6:10])
	return address == performanceNameAddress
}

// PerformanceEditBufferDumpRequest encodes the documented bulk-header request
// for one current Performance. Dave's physical catalog currently registers
// only device 0 behind an identity-pinned, bounded transaction collector.
func PerformanceEditBufferDumpRequest(deviceNumber uint8) ([]byte, error) {
	if err := validateDeviceNumber(deviceNumber); err != nil {
		return nil, err
	}
	address := performanceEditBufferBulkHeaderAddress
	return []byte{
		sysexStart, ManufacturerID, 0x20 | deviceNumber, GroupHigh, GroupLow, ModelID,
		address[0], address[1], address[2], address[3], sysexEnd,
	}, nil
}

// DecodePerformanceEditBufferDumpRequest recognizes only the documented outer
// current-Performance bulk-header request.
func DecodePerformanceEditBufferDumpRequest(message []byte) (uint8, error) {
	if len(message) != 11 {
		return 0, fmt.Errorf("Yamaha M Performance bulk request must be 11 bytes, got %d", len(message))
	}
	if message[0] != sysexStart || message[10] != sysexEnd ||
		message[1] != ManufacturerID || message[2]&0xf0 != 0x20 ||
		message[3] != GroupHigh || message[4] != GroupLow || message[5] != ModelID {
		return 0, errors.New("not a documented Yamaha M Performance bulk request")
	}
	if err := validate7Bit(message[1:10]); err != nil {
		return 0, err
	}
	var address Address
	copy(address[:], message[6:10])
	if address != performanceEditBufferBulkHeaderAddress {
		return 0, fmt.Errorf("Yamaha M Performance bulk request address is % X, expected % X", address, performanceEditBufferBulkHeaderAddress)
	}
	return message[2] & 0x0f, nil
}

// IsPerformanceBulkRecordCandidate reports whether a frame claims the current
// Yamaha M bulk envelope. It lets collectors ignore unrelated ambient MIDI
// while still failing closed on malformed records that claim this protocol.
func IsPerformanceBulkRecordCandidate(message []byte) bool {
	return len(message) >= 5 && message[0] == sysexStart && message[1] == ManufacturerID &&
		message[2]&0xf0 == 0x00 && message[3] == GroupHigh && message[4] == GroupLow
}

// DecodePerformanceBulkRecord validates one current-Performance bulk record.
// Device numbers other than zero remain disabled until physical fixtures can
// resolve a discrepancy between the documented checksum formula and reported
// nonzero-device behavior.
func DecodePerformanceBulkRecord(message []byte) (PerformanceBulkRecord, error) {
	if len(message) > MaxPerformanceBulkRecordBytes {
		return PerformanceBulkRecord{}, fmt.Errorf("Yamaha M Performance bulk record exceeds %d bytes", MaxPerformanceBulkRecordBytes)
	}
	if len(message) < 14 {
		return PerformanceBulkRecord{}, fmt.Errorf("Yamaha M Performance bulk record must be at least 14 bytes, got %d", len(message))
	}
	if !IsPerformanceBulkRecordCandidate(message) || message[len(message)-1] != sysexEnd || message[7] != ModelID {
		return PerformanceBulkRecord{}, errors.New("not a documented Yamaha M bulk record")
	}
	if err := validate7Bit(message[1 : len(message)-1]); err != nil {
		return PerformanceBulkRecord{}, err
	}
	deviceNumber := message[2] & 0x0f
	if deviceNumber != 0 {
		return PerformanceBulkRecord{}, errors.New("Yamaha M Performance bulk decoding for nonzero device numbers requires a physical checksum fixture")
	}
	wireCount := int(message[5])<<7 | int(message[6])
	if wireCount < 5 || wireCount > MaxPerformanceBulkDataBytes+5 {
		return PerformanceBulkRecord{}, fmt.Errorf("Yamaha M Performance bulk byte count must be 5..%d, got %d", MaxPerformanceBulkDataBytes+5, wireCount)
	}
	if len(message) != wireCount+9 {
		return PerformanceBulkRecord{}, fmt.Errorf("Yamaha M Performance bulk byte count %d requires %d frame bytes, got %d", wireCount, wireCount+9, len(message))
	}
	var address Address
	copy(address[:], message[8:12])
	data := message[12 : len(message)-2]
	checksum := message[len(message)-2]
	sum := int(ModelID) + int(checksum)
	for _, value := range address {
		sum += int(value)
	}
	for _, value := range data {
		sum += int(value)
	}
	if sum&0x7f != 0 {
		return PerformanceBulkRecord{}, errors.New("Yamaha M Performance bulk checksum is invalid")
	}
	expectedSize, kind, ok := performanceBulkBlock(address)
	if !ok {
		return PerformanceBulkRecord{}, fmt.Errorf("Yamaha M Performance bulk address % X is outside the documented current-Performance table", address)
	}
	if len(data) != expectedSize {
		return PerformanceBulkRecord{}, fmt.Errorf("Yamaha M Performance bulk address % X requires %d data bytes, got %d", address, expectedSize, len(data))
	}
	if address == performanceNameAddress {
		if err := validatePerformanceName(data); err != nil {
			return PerformanceBulkRecord{}, err
		}
	}
	return PerformanceBulkRecord{DeviceNumber: deviceNumber, Kind: kind, Address: address, Data: append([]byte(nil), data...)}, nil
}

func performanceBulkBlock(address Address) (int, PerformanceBulkRecordKind, bool) {
	if address == performanceEditBufferBulkHeaderAddress {
		return 0, PerformanceBulkHeader, true
	}
	if address == performanceEditBufferBulkFooterAddress {
		return 0, PerformanceBulkFooter, true
	}
	if address[3] != 0 {
		return 0, "", false
	}
	if address == (Address{0x00, 0x00, 0x7f, 0x00}) {
		return 6, PerformanceBulkData, true
	}
	if address[0] == 0x06 {
		if size, ok := performanceCommonBlockSize(address[1], address[2]); ok {
			return size, PerformanceBulkData, true
		}
	}
	if address[0]&0xf0 == 0x10 {
		if size, ok := performancePartBlockSize(address[1], address[2]); ok {
			return size, PerformanceBulkData, true
		}
	}
	if address[0]&0xf0 == 0x20 {
		switch {
		case address[1] <= 0x04:
			sizes := [...]int{36, 40, 54, 48, 106}
			return sizes[address[1]], PerformanceBulkData, true
		case address[1] == 0x10 && address[2] <= 72:
			return 64, PerformanceBulkData, true
		}
	}
	if address[0]&0xf0 == 0x30 {
		switch {
		case address[1] == 0x00 && address[2] <= 1:
			if address[2] == 0 {
				return 82, PerformanceBulkData, true
			}
			return 70, PerformanceBulkData, true
		case address[1] == 0x01 && address[2] <= 7:
			return 39, PerformanceBulkData, true
		case address[1] == 0x02 && address[2] <= 7:
			return 76, PerformanceBulkData, true
		}
	}
	if address[0]&0xf0 == 0x40 {
		switch {
		case address[1] == 0x00 && address[2] == 0:
			return 110, PerformanceBulkData, true
		case address[1] == 0x01 && address[2] <= 2:
			return 39, PerformanceBulkData, true
		case address[1] == 0x02 && address[2] <= 2:
			return 78, PerformanceBulkData, true
		case address[1] == 0x03 && address[2] <= 1:
			return 39, PerformanceBulkData, true
		case address[1] == 0x04 && address[2] <= 1:
			return 30, PerformanceBulkData, true
		case address[1] == 0x05 && address[2] == 0:
			return 34, PerformanceBulkData, true
		}
	}
	return 0, "", false
}

func performanceCommonBlockSize(second, third byte) (int, bool) {
	if second == 0x00 {
		switch third {
		case 0x00:
			return 20, true
		case 0x01:
			return 29, true
		case 0x02, 0x03:
			return 86, true
		case 0x04, 0x05, 0x07, 0x08, 0x0b:
			return 52, true
		case 0x06, 0x0f:
			return 14, true
		case 0x09:
			return 68, true
		case 0x0a:
			return 34, true
		case 0x0c:
			return 12, true
		case 0x0d:
			return 90, true
		case 0x0e:
			return 42, true
		case 0x10, 0x20:
			return 3004, true
		case 0x11, 0x21:
			return 3000, true
		case 0x12:
			return 20, true
		}
	}
	switch {
	case second == 0x01 && third <= 7:
		return 102, true
	case second == 0x02 && third <= 7:
		return 19, true
	case second == 0x03 && third <= 7:
		return 44, true
	case second == 0x04 && third <= 7:
		return 16, true
	case second == 0x05 && third <= 31:
		return 16, true
	case second == 0x06 && isLayerBlock(third):
		return 4, true
	case second == 0x07 && isLayerBlock(third):
		return 20, true
	case second == 0x08 && isLayerMemberBlock(third):
		return 102, true
	case second == 0x09 && third == 0:
		return 8, true
	default:
		return 0, false
	}
}

func performancePartBlockSize(second, third byte) (int, bool) {
	if second == 0x00 {
		switch third {
		case 0x00:
			return 20, true
		case 0x01:
			return 81, true
		case 0x02:
			return 94, true
		case 0x03:
			return 62, true
		case 0x04, 0x05:
			return 52, true
		case 0x06:
			return 100, true
		case 0x07:
			return 68, true
		case 0x08:
			return 26, true
		case 0x09:
			return 64, true
		}
	}
	switch {
	case second == 0x03 && third <= 7:
		return 80, true
	case second == 0x04 && third <= 7:
		return 16, true
	case second == 0x05 && third <= 31:
		return 18, true
	case second == 0x06 && isLayerBlock(third):
		return 4, true
	case second == 0x07 && isLayerBlock(third):
		return 20, true
	case second == 0x08 && isLayerMemberBlock(third):
		return 102, true
	default:
		return 0, false
	}
}

func isLayerBlock(value byte) bool {
	return value == 0x00 || value == 0x10 || value == 0x20 || value == 0x30
}

func isLayerMemberBlock(value byte) bool {
	return value>>4 <= 3 && value&0x0f <= 7
}

// DecodeParameterChange validates a device-to-host parameter observation. It
// is bounded before scanning and always returns an independent data slice.
func DecodeParameterChange(message []byte) (ParameterChange, error) {
	if len(message) > 11+maxParameterData {
		return ParameterChange{}, fmt.Errorf("Yamaha M parameter change exceeds %d data bytes", maxParameterData)
	}
	if len(message) < 12 {
		return ParameterChange{}, fmt.Errorf("Yamaha M parameter change must contain data, got %d bytes", len(message))
	}
	if message[0] != sysexStart || message[len(message)-1] != sysexEnd ||
		message[1] != ManufacturerID || message[2]&0xf0 != 0x10 ||
		message[3] != GroupHigh || message[4] != GroupLow || message[5] != ModelID {
		return ParameterChange{}, errors.New("not a documented Yamaha M parameter change")
	}
	if err := validate7Bit(message[1 : len(message)-1]); err != nil {
		return ParameterChange{}, err
	}
	change := ParameterChange{DeviceNumber: message[2] & 0x0f}
	copy(change.Address[:], message[6:10])
	change.Data = append([]byte(nil), message[10:len(message)-1]...)
	return change, nil
}

// encodePerformanceNameObservation exists only for same-package golden tests.
// Production device responses are built privately by the twin and validated
// through DecodePerformanceNameObservation.
func encodePerformanceNameObservation(deviceNumber uint8, name []byte) ([]byte, error) {
	if err := validateDeviceNumber(deviceNumber); err != nil {
		return nil, err
	}
	if err := validatePerformanceName(name); err != nil {
		return nil, err
	}
	address := performanceNameAddress
	message := make([]byte, 0, 31)
	message = append(message, sysexStart, ManufacturerID, 0x10|deviceNumber, GroupHigh, GroupLow, ModelID)
	message = append(message, address[:]...)
	message = append(message, name...)
	message = append(message, sysexEnd)
	return message, nil
}

// DecodePerformanceNameObservation accepts only the expected device number,
// address, and documented 20-byte character domain.
func DecodePerformanceNameObservation(message []byte, expectedDeviceNumber uint8) ([PerformanceNameSize]byte, error) {
	var name [PerformanceNameSize]byte
	if err := validateDeviceNumber(expectedDeviceNumber); err != nil {
		return name, err
	}
	change, err := DecodeParameterChange(message)
	if err != nil {
		return name, err
	}
	if change.DeviceNumber != expectedDeviceNumber {
		return name, fmt.Errorf("Yamaha M response device number is %d, expected %d", change.DeviceNumber, expectedDeviceNumber)
	}
	if change.Address != performanceNameAddress {
		return name, fmt.Errorf("Yamaha M response address is % X, expected Performance name", change.Address)
	}
	if err := validatePerformanceName(change.Data); err != nil {
		return name, err
	}
	copy(name[:], change.Data)
	return name, nil
}

// ValidatePerformanceName checks the exact documented fixed-width character
// domain without encoding a parameter-change frame.
func ValidatePerformanceName(name []byte) error {
	return validatePerformanceName(name)
}

func validatePerformanceName(name []byte) error {
	if len(name) != PerformanceNameSize {
		return fmt.Errorf("Yamaha M Performance name must be exactly %d bytes, got %d", PerformanceNameSize, len(name))
	}
	for i, value := range name {
		if value != 0x00 && (value < 0x20 || value > 0x7e) {
			return fmt.Errorf("Yamaha M Performance name byte %d is outside 00 or 20..7E: 0x%02X", i, value)
		}
	}
	return nil
}

func validateDeviceNumber(deviceNumber uint8) error {
	if deviceNumber > 0x0f {
		return fmt.Errorf("Yamaha M device number must be 0..15, got %d", deviceNumber)
	}
	return nil
}

func validateAddress(address Address) error {
	return validate7Bit(address[:])
}

func validate7Bit(data []byte) error {
	for i, value := range data {
		if value > 0x7f {
			return fmt.Errorf("Yamaha M SysEx data byte %d is not 7-bit: 0x%02X", i, value)
		}
	}
	return nil
}

func modelBytes(model Model) (byte, byte, error) {
	switch model {
	case MontageM6:
		return 0x65, 0x06, nil
	case MontageM7:
		return 0x66, 0x06, nil
	case MontageM8X:
		return 0x67, 0x06, nil
	case MODXM6:
		return 0x6e, 0x06, nil
	case MODXM7:
		return 0x6f, 0x06, nil
	case MODXM8:
		return 0x70, 0x06, nil
	default:
		return 0, 0, fmt.Errorf("unknown Yamaha M model %d", model)
	}
}

func modelForBytes(high, low byte) (Model, error) {
	for _, model := range []Model{MontageM6, MontageM7, MontageM8X, MODXM6, MODXM7, MODXM8} {
		wantHigh, wantLow, _ := modelBytes(model)
		if high == wantHigh && low == wantLow {
			return model, nil
		}
	}
	return 0, fmt.Errorf("unknown Yamaha M family bytes %02X %02X", high, low)
}

func equalBytes(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
