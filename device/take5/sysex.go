// Package take5 implements a bounded, transport-free codec for the exact
// Sequential Take 5 MIDI messages documented in Take 5 MIDI Implementation
// V2, pp. 4-6 and 8-17. Source/version and deliberate coverage exclusions are
// recorded in docs/sources/sequential-take5-midi-implementation-v2.md.
//
// Page 1 says SysEx can receive and transmit data including programs, while
// pp. 15-16 specify request/response frames without exact receive/write
// semantics. This package therefore keeps all writes disabled as a safety
// boundary: it decodes dump frames for inspection/replay only and does not
// model any persistent write operation.
package take5

import (
	"errors"
	"fmt"

	"github.com/misofm/dave/protocol"
)

const (
	ManufacturerID = 0x01 // DSI ID, p. 14-16.
	ModelID        = 0x35 // Take 5 ID, p. 14-16.

	sysexStart = 0xf0
	sysexEnd   = 0xf7

	requestProgramCommand    = 0x05
	requestEditBufferCommand = 0x06
	programDataCommand       = 0x02
	editBufferDataCommand    = 0x03

	// ProgramDumpSize and EditBufferDumpSize include F0 and F7. These are the
	// documented 4695 and 4693 MIDI-byte sizes on p. 16.
	ProgramDumpSize    = 4695
	EditBufferDumpSize = 4693
	PackedDataSize     = 4688
)

// ProgramAddress identifies the documented program-dump request target.
// Requests select user bank 0..7 and program 0..127 (p. 15).
type ProgramAddress struct {
	Bank    uint8
	Program uint8
}

// ProgramDumpAddress identifies the address reported by a program dump.
// Dumps report bank 0..15 and program 1..16 (p. 16).
type ProgramDumpAddress struct {
	Bank    uint8
	Program uint8
}

// DumpKind identifies a documented Take 5 program-related SysEx frame.
type DumpKind uint8

const (
	RequestProgramDump    DumpKind = requestProgramCommand
	RequestEditBufferDump DumpKind = requestEditBufferCommand
	ProgramDataDump       DumpKind = programDataCommand
	EditBufferDataDump    DumpKind = editBufferDataCommand
)

// DumpMessage is a validated dump request or response. Packed is present only
// in data dumps and is always an independent 4,688-byte 7-bit copy.
type DumpMessage struct {
	Kind    DumpKind
	Request ProgramAddress
	Program ProgramDumpAddress
	Packed  []byte
}

// ProgramDumpRequest encodes the exact p. 15 request frame.
func ProgramDumpRequest(address ProgramAddress) ([]byte, error) {
	if address.Bank > 7 {
		return nil, fmt.Errorf("Take 5 program-request bank must be 0..7, got %d", address.Bank)
	}
	if address.Program > 127 {
		return nil, fmt.Errorf("Take 5 program-request number must be 0..127, got %d", address.Program)
	}
	return []byte{sysexStart, ManufacturerID, ModelID, requestProgramCommand, address.Bank, address.Program, sysexEnd}, nil
}

// EditBufferDumpRequest encodes the exact p. 15 request frame.
func EditBufferDumpRequest() []byte {
	return []byte{sysexStart, ManufacturerID, ModelID, requestEditBufferCommand, sysexEnd}
}

// EncodeProgramDataDump encodes an observed/documented device response frame.
// It must not be read as support for sending a program write to a Take 5.
func EncodeProgramDataDump(address ProgramDumpAddress, packed []byte) ([]byte, error) {
	if err := validateDumpAddress(address); err != nil {
		return nil, err
	}
	if err := validatePacked(packed); err != nil {
		return nil, err
	}
	message := make([]byte, 0, ProgramDumpSize)
	message = append(message, sysexStart, ManufacturerID, ModelID, programDataCommand, address.Bank, address.Program)
	message = append(message, packed...)
	message = append(message, sysexEnd)
	return message, nil
}

// EncodeEditBufferDataDump encodes an observed/documented edit-buffer response
// frame. The p. 16 response format is not documentation for a received write.
func EncodeEditBufferDataDump(packed []byte) ([]byte, error) {
	if err := validatePacked(packed); err != nil {
		return nil, err
	}
	message := make([]byte, 0, EditBufferDumpSize)
	message = append(message, sysexStart, ManufacturerID, ModelID, editBufferDataCommand)
	message = append(message, packed...)
	message = append(message, sysexEnd)
	return message, nil
}

// DecodeDumpMessage accepts only the p. 15-16 program/edit-buffer requests
// and data dumps. It rejects every other Sequential model, command, length,
// address and non-7-bit data byte.
func DecodeDumpMessage(message []byte) (DumpMessage, error) {
	if len(message) > ProgramDumpSize {
		return DumpMessage{}, fmt.Errorf("Take 5 SysEx exceeds maximum dump size of %d bytes", ProgramDumpSize)
	}
	if len(message) < 2 || message[0] != sysexStart || message[len(message)-1] != sysexEnd {
		return DumpMessage{}, errors.New("Take 5 SysEx must begin with F0 and end with F7")
	}
	if len(message) < 5 || message[1] != ManufacturerID || message[2] != ModelID {
		return DumpMessage{}, errors.New("not a Sequential Take 5 SysEx message")
	}
	if err := validate7Bit(message[1 : len(message)-1]); err != nil {
		return DumpMessage{}, err
	}
	switch message[3] {
	case requestProgramCommand:
		if len(message) != 7 {
			return DumpMessage{}, fmt.Errorf("Take 5 program-dump request must be 7 bytes, got %d", len(message))
		}
		if message[4] > 7 {
			return DumpMessage{}, fmt.Errorf("Take 5 program-request bank must be 0..7, got %d", message[4])
		}
		return DumpMessage{Kind: RequestProgramDump, Request: ProgramAddress{Bank: message[4], Program: message[5]}}, nil
	case requestEditBufferCommand:
		if len(message) != 5 {
			return DumpMessage{}, fmt.Errorf("Take 5 edit-buffer request must be 5 bytes, got %d", len(message))
		}
		return DumpMessage{Kind: RequestEditBufferDump}, nil
	case programDataCommand:
		if len(message) != ProgramDumpSize {
			return DumpMessage{}, fmt.Errorf("Take 5 program dump must be %d bytes, got %d", ProgramDumpSize, len(message))
		}
		address := ProgramDumpAddress{Bank: message[4], Program: message[5]}
		if err := validateDumpAddress(address); err != nil {
			return DumpMessage{}, err
		}
		return DumpMessage{Kind: ProgramDataDump, Program: address, Packed: copyBytes(message[6 : len(message)-1])}, nil
	case editBufferDataCommand:
		if len(message) != EditBufferDumpSize {
			return DumpMessage{}, fmt.Errorf("Take 5 edit-buffer dump must be %d bytes, got %d", EditBufferDumpSize, len(message))
		}
		return DumpMessage{Kind: EditBufferDataDump, Packed: copyBytes(message[4 : len(message)-1])}, nil
	default:
		return DumpMessage{}, fmt.Errorf("unsupported Take 5 dump command 0x%02X", message[3])
	}
}

func validateDumpAddress(address ProgramDumpAddress) error {
	if address.Bank > 15 {
		return fmt.Errorf("Take 5 program-dump bank must be 0..15, got %d", address.Bank)
	}
	if address.Program < 1 || address.Program > 16 {
		return fmt.Errorf("Take 5 program-dump program must be 1..16, got %d", address.Program)
	}
	return nil
}

func validatePacked(packed []byte) error {
	if len(packed) != PackedDataSize {
		return fmt.Errorf("Take 5 packed dump data must be exactly %d bytes, got %d", PackedDataSize, len(packed))
	}
	return validate7Bit(packed)
}

func validate7Bit(data []byte) error {
	for i, value := range data {
		if value > 0x7f {
			return fmt.Errorf("Take 5 SysEx data byte %d is not 7-bit: 0x%02X", i, value)
		}
	}
	return nil
}

func copyBytes(input []byte) []byte { return append([]byte(nil), input...) }

// PackMSBitPackets implements p. 17's eight-byte packet rule: one 7-bit
// header contains the MS bits of the following at-most-seven input bytes.
// It is generic because pp. 16-17 do not document the required padding layout
// that maps a 4,096-byte Take 5 edit buffer to its 4,688-byte dump payload.
func PackMSBitPackets(input []byte) []byte {
	if len(input) == 0 {
		return nil
	}
	output := make([]byte, 0, len(input)+(len(input)+6)/7)
	for len(input) > 0 {
		count := len(input)
		if count > 7 {
			count = 7
		}
		var bits byte
		for i := 0; i < count; i++ {
			bits |= (input[i] >> 7) << uint(i)
		}
		output = append(output, bits)
		for i := 0; i < count; i++ {
			output = append(output, input[i]&0x7f)
		}
		input = input[count:]
	}
	return output
}

// UnpackMSBitPackets decodes only complete p. 17 eight-byte packets. A final
// short packet has no documented padding convention and is rejected.
func UnpackMSBitPackets(packed []byte) ([]byte, error) {
	if len(packed)%8 != 0 {
		return nil, fmt.Errorf("Take 5 packed MS-bit data must contain complete 8-byte packets, got %d bytes", len(packed))
	}
	if err := validate7Bit(packed); err != nil {
		return nil, err
	}
	output := make([]byte, 0, len(packed)/8*7)
	for i := 0; i < len(packed); i += 8 {
		bits := packed[i]
		for j := 0; j < 7; j++ {
			output = append(output, packed[i+1+j]|((bits>>uint(j))&1)<<7)
		}
	}
	return output, nil
}

// InquiryRequest is the universal non-realtime Device Inquiry request from p.
// 14. DeviceID is a 7-bit MIDI channel/device ID; 127 is the documented
// broadcast value that always receives a reply.
func InquiryRequest(deviceID uint8) ([]byte, error) {
	if deviceID > 0x7f {
		return nil, fmt.Errorf("MIDI device ID must be 0..127, got %d", deviceID)
	}
	return []byte{sysexStart, 0x7e, deviceID, 0x06, 0x01, sysexEnd}, nil
}

// DecodeInquiryRequest validates the p. 14 universal non-realtime request and
// returns its 7-bit MIDI device ID. It does not decide whether that ID matches
// a device's configured MIDI channel.
func DecodeInquiryRequest(message []byte) (uint8, error) {
	if len(message) != 6 {
		return 0, fmt.Errorf("universal identity inquiry request must be 6 bytes, got %d", len(message))
	}
	if message[0] != sysexStart || message[5] != sysexEnd || message[1] != 0x7e || message[3] != 0x06 || message[4] != 0x01 {
		return 0, errors.New("not a universal non-realtime identity inquiry request")
	}
	if message[2] > 0x7f {
		return 0, fmt.Errorf("MIDI device ID is not 7-bit: 0x%02X", message[2])
	}
	return message[2], nil
}

// IdentityReply is the exact Take 5 identity data described on p. 14.
type IdentityReply struct {
	DeviceID uint8
	OSHigh   uint8
	OSMiddle uint8
	OSLow    uint8
}

// EncodeIdentityReply encodes the p. 14 universal non-realtime inquiry reply.
func EncodeIdentityReply(reply IdentityReply) ([]byte, error) {
	if reply.DeviceID > 0x7f || reply.OSHigh > 0x7f || reply.OSMiddle > 0x7f || reply.OSLow > 0x7f {
		return nil, errors.New("Take 5 identity reply fields must be 7-bit")
	}
	return []byte{sysexStart, 0x7e, reply.DeviceID, 0x06, 0x02, ManufacturerID, ModelID, 0x01, 0x00, 0x00, reply.OSHigh, reply.OSMiddle, reply.OSLow, sysexEnd}, nil
}

// DecodeIdentityReply validates all fixed model/family/header bytes from p.
// 14 and returns the device ID and three documented OS version bytes.
func DecodeIdentityReply(message []byte) (IdentityReply, error) {
	if len(message) != 14 {
		return IdentityReply{}, fmt.Errorf("Take 5 identity reply must be 14 bytes, got %d", len(message))
	}
	if message[0] != sysexStart || message[13] != sysexEnd || message[1] != 0x7e || message[3] != 0x06 || message[4] != 0x02 {
		return IdentityReply{}, errors.New("not a universal non-realtime identity reply")
	}
	if err := validate7Bit(message[1:13]); err != nil {
		return IdentityReply{}, err
	}
	if message[5] != ManufacturerID || message[6] != ModelID || message[7] != 0x01 || message[8] != 0x00 || message[9] != 0x00 {
		return IdentityReply{}, errors.New("not a Sequential Take 5 identity reply")
	}
	return IdentityReply{DeviceID: message[2], OSHigh: message[10], OSMiddle: message[11], OSLow: message[12]}, nil
}

// ControlChange is one full three-byte MIDI CC message from the additional
// Take 5 controller table (pp. 4-6). Channel is one-based (1..16), matching
// the rest of Dave; its encoded status nibble is zero-based. Only documented
// CCs 1..89 are accepted.
type ControlChange struct {
	Channel    uint8
	Controller uint8
	Value      uint8
}

func EncodeControlChange(change ControlChange) ([]byte, error) {
	if err := validateControlChange(change); err != nil {
		return nil, err
	}
	return []byte{0xb0 | (change.Channel - 1), change.Controller, change.Value}, nil
}

func DecodeControlChange(message []byte) (ControlChange, error) {
	if len(message) != 3 || message[0]&0xf0 != 0xb0 || message[1] > 0x7f || message[2] > 0x7f {
		return ControlChange{}, errors.New("Take 5 control change must be one 7-bit three-byte CC message")
	}
	change := ControlChange{Channel: (message[0] & 0x0f) + 1, Controller: message[1], Value: message[2]}
	if err := validateControlChange(change); err != nil {
		return ControlChange{}, err
	}
	return change, nil
}

func validateControlChange(change ControlChange) error {
	if change.Channel < 1 || change.Channel > 16 {
		return fmt.Errorf("MIDI channel must be 1..16, got %d", change.Channel)
	}
	max, ok := additionalCCMaximum(change.Controller)
	if !ok {
		return fmt.Errorf("Take 5 additional controller %d is not documented", change.Controller)
	}
	if change.Value > max {
		return fmt.Errorf("Take 5 controller %d value must be 0..%d, got %d", change.Controller, max, change.Value)
	}
	return nil
}

func additionalCCMaximum(controller uint8) (uint8, bool) {
	if controller < 1 || controller > 89 {
		return 0, false
	}
	switch controller {
	case 5, 8, 13, 77, 82:
		return 4, true
	case 16, 21, 23, 29, 30, 31, 39, 44, 51, 58, 68, 73, 78, 79, 83, 84, 87, 88:
		return 1, true
	case 17:
		return 8, true
	case 22:
		return 10, true
	case 60, 61, 69, 72:
		return 2, true
	case 62:
		return 3, true
	case 63, 71:
		return 7, true
	case 70:
		return 5, true
	case 85:
		return 12, true
	case 86:
		return 24, true
	case 89:
		return 44, true
	default:
		return 127, true
	}
}

// NRPN is the explicit four-CC NRPN form shown on pp. 8-9. The codec emits
// status on every CC rather than relying on transport-level running status.
// Channel is one-based (1..16), matching ControlChange.
type NRPN struct {
	Channel uint8
	Number  uint16
	Value   uint16
}

func EncodeNRPN(parameter NRPN) ([4]protocol.Message, error) {
	if err := validateNRPN(parameter); err != nil {
		return [4]protocol.Message{}, err
	}
	return protocol.NRPNMessages(int(parameter.Channel), int(parameter.Number), int(parameter.Value))
}

func DecodeNRPN(messages [4]protocol.Message) (NRPN, error) {
	status := messages[0][0]
	if status&0xf0 != 0xb0 || messages[1][0] != status || messages[2][0] != status || messages[3][0] != status || messages[0][1] != 99 || messages[1][1] != 98 || messages[2][1] != 6 || messages[3][1] != 38 {
		return NRPN{}, errors.New("not a complete Take 5 NRPN CC sequence")
	}
	for _, message := range messages {
		if message[2] > 0x7f {
			return NRPN{}, errors.New("Take 5 NRPN values must be 7-bit")
		}
	}
	parameter := NRPN{
		Channel: (status & 0x0f) + 1,
		Number:  uint16(messages[0][2])<<7 | uint16(messages[1][2]),
		Value:   uint16(messages[2][2])<<7 | uint16(messages[3][2]),
	}
	if err := validateNRPN(parameter); err != nil {
		return NRPN{}, err
	}
	return parameter, nil
}

func validateNRPN(parameter NRPN) error {
	if parameter.Channel < 1 || parameter.Channel > 16 {
		return fmt.Errorf("MIDI channel must be 1..16, got %d", parameter.Channel)
	}
	min, max, ok := nrpnRange(parameter.Number)
	if !ok {
		return fmt.Errorf("Take 5 NRPN %d is undocumented or has no documented unsigned encoding", parameter.Number)
	}
	if parameter.Value < min || parameter.Value > max {
		return fmt.Errorf("Take 5 NRPN %d value must be %d..%d, got %d", parameter.Number, min, max, parameter.Value)
	}
	return nil
}

func nrpnRange(number uint16) (uint16, uint16, bool) {
	switch {
	case number == 0:
		return 30, 249, true
	case number >= 1 && number <= 3:
		return 0, 127, true
	case number == 4 || number == 6 || number == 7 || number == 11 || number == 12 || number == 16 || number == 21 || number == 23 || number == 47 || number == 54 || number == 56 || number == 60 || number == 64 || number == 66 || number == 71 || number == 73:
		return 0, 1, true
	case number == 5 || number == 8 || number == 13 || number == 63 || number == 70:
		return 0, 4, true
	case number == 10 || number == 15 || (number >= 18 && number <= 20) || (number >= 24 && number <= 28) || (number >= 31 && number <= 39) || (number >= 41 && number <= 45) || (number >= 48 && number <= 52) || number == 61 || number == 68:
		return 0, 127, true
	case number == 17:
		return 0, 8, true
	case number == 22:
		return 0, 10, true
	case number == 29:
		return 0, 1023, true
	case number == 40 || number == 108 || (number >= 109 && number <= 124):
		return 0, 54, true
	case number == 46 || number == 53 || number == 62 || number == 69 || (number >= 93 && number <= 107):
		return 0, 255, true
	case number == 55 || number == 59 || number == 164 || number == 165 || number == 4101 || number == 4102 || number == 4103 || number == 4113 || number == 4116:
		return 0, 2, true
	case number == 57:
		return 0, 5, true
	case number == 58 || number == 4119 || number == 167:
		return 0, 7, true
	case number == 65 || number == 72:
		return 0, 15, true
	case number == 75:
		return 0, 12, true
	case number == 76:
		return 0, 24, true
	case number >= 77 && number <= 92:
		return 0, 19, true
	case number == 163 || number == 168 || number == 169 || number == 171 || number == 4198 || number == 4199 || (number >= 4100 && number <= 4100) || (number >= 4104 && number <= 4106) || (number >= 4108 && number <= 4112) || number == 4115 || number == 4118 || number == 4121 || number == 4122:
		return 0, 1, true
	case number == 166:
		return 0, 3, true
	case number == 170:
		return 0, 44, true
	case number == 4114:
		return 0, 4, true
	case number == 4096:
		return 0, 24, true
	case number == 4097:
		return 0, 100, true
	case number == 4098:
		return 0, 16, true
	case number == 4099:
		return 0, 5, true
	case number == 4107:
		return 0, 3, true
	case number == 4117:
		return 0, 63, true
	case number == 4120:
		return 0, 6, true
	default:
		return 0, 0, false
	}
}
