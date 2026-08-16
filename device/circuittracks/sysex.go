// Package circuittracks implements the documented Circuit Tracks synth-patch
// SysEx messages. It intentionally has no MIDI transport or device I/O.
package circuittracks

import (
	"errors"
	"fmt"
	"time"
)

const (
	PatchSize        = 340
	StoredPatchCount = 64

	// MinimumInterMessageSpacing is the documented minimum spacing between
	// consecutive synth-patch SysEx messages. The codec does not sleep or do
	// I/O; a session must enforce this before reporting a message as sent.
	MinimumInterMessageSpacing = 20 * time.Millisecond

	currentPatchCommand = 0x00
	replacePatchCommand = 0x01
	patchDumpCommand    = 0x40

	sysexStart = 0xf0
	sysexEnd   = 0xf7
)

var novationCircuitTracksHeader = [...]byte{0x00, 0x20, 0x29, 0x01, 0x64}

// SynthPart identifies the Circuit Tracks synth part targeted by a patch
// message.
type SynthPart uint8

const (
	Synth1 SynthPart = 0
	Synth2 SynthPart = 1
)

// MessageKind identifies one documented Circuit Tracks synth-patch message.
type MessageKind uint8

const (
	CurrentPatchDumpRequest MessageKind = patchDumpCommand
	ReplaceCurrentPatch     MessageKind = currentPatchCommand
	ReplaceStoredPatch      MessageKind = replacePatchCommand
)

// PatchMessage is the validated representation of a documented synth-patch
// SysEx message. Patch is set only for replacement messages.
type PatchMessage struct {
	Kind  MessageKind
	Part  SynthPart
	Slot  uint8
	Patch []byte
}

// CurrentPatchRequest encodes the documented nine-byte request for the active
// Synth 1 or Synth 2 patch. Circuit Tracks replies on USB MIDI with a Replace
// Current Patch message when it accepts the request.
func CurrentPatchRequest(part SynthPart) ([]byte, error) {
	if err := validatePart(part); err != nil {
		return nil, err
	}
	return []byte{
		sysexStart,
		novationCircuitTracksHeader[0],
		novationCircuitTracksHeader[1],
		novationCircuitTracksHeader[2],
		novationCircuitTracksHeader[3],
		novationCircuitTracksHeader[4],
		patchDumpCommand,
		byte(part),
		sysexEnd,
	}, nil
}

// EncodeReplaceCurrentPatch encodes a 350-byte volatile replacement message.
// It changes only the current synth sound in RAM for the selected part.
func EncodeReplaceCurrentPatch(part SynthPart, patch []byte) ([]byte, error) {
	if err := validatePart(part); err != nil {
		return nil, err
	}
	if err := validatePatch(patch); err != nil {
		return nil, err
	}

	message := makeMessage(currentPatchCommand)
	message = append(message, byte(part), 0x00)
	message = append(message, patch...)
	message = append(message, sysexEnd)
	return message, nil
}

// EncodeReplaceStoredPatch encodes a 350-byte persistent replacement message
// for one of the 64 documented patch slots. The caller is responsible for the
// authorization, backup, pacing, and verification required by the session.
func EncodeReplaceStoredPatch(slot int, patch []byte) ([]byte, error) {
	if slot < 0 || slot >= StoredPatchCount {
		return nil, fmt.Errorf("stored patch slot must be in 0..%d, got %d", StoredPatchCount-1, slot)
	}
	if err := validatePatch(patch); err != nil {
		return nil, err
	}

	message := makeMessage(replacePatchCommand)
	message = append(message, byte(slot), 0x00)
	message = append(message, patch...)
	message = append(message, sysexEnd)
	return message, nil
}

// DecodePatchMessage accepts exactly the documented Current Patch Dump Request,
// Replace Current Patch, and Replace Patch frames. It rejects unsupported
// commands, malformed headers, non-7-bit data, bad reserved bytes, and bad
// payload lengths.
func DecodePatchMessage(message []byte) (PatchMessage, error) {
	if len(message) < 2 || message[0] != sysexStart || message[len(message)-1] != sysexEnd {
		return PatchMessage{}, errors.New("Circuit Tracks SysEx must begin with F0 and end with F7")
	}
	if len(message) < 7 || !hasHeader(message) {
		return PatchMessage{}, errors.New("not a Circuit Tracks synth-patch SysEx message")
	}
	if len(message) > replacementMessageSize() {
		return PatchMessage{}, fmt.Errorf("Circuit Tracks synth-patch SysEx exceeds maximum size of %d bytes", replacementMessageSize())
	}
	for i, value := range message[1 : len(message)-1] {
		if value > 0x7f {
			return PatchMessage{}, fmt.Errorf("SysEx data byte %d is not 7-bit: 0x%02X", i+1, value)
		}
	}

	switch message[6] {
	case patchDumpCommand:
		if len(message) != 9 {
			return PatchMessage{}, fmt.Errorf("current patch request must be 9 bytes, got %d", len(message))
		}
		part := SynthPart(message[7])
		if err := validatePart(part); err != nil {
			return PatchMessage{}, err
		}
		return PatchMessage{Kind: CurrentPatchDumpRequest, Part: part}, nil
	case currentPatchCommand:
		part, patch, err := decodeReplacement(message)
		if err != nil {
			return PatchMessage{}, err
		}
		return PatchMessage{Kind: ReplaceCurrentPatch, Part: part, Patch: patch}, nil
	case replacePatchCommand:
		if len(message) != replacementMessageSize() {
			return PatchMessage{}, fmt.Errorf("stored patch replacement must be %d bytes, got %d", replacementMessageSize(), len(message))
		}
		if message[8] != 0 {
			return PatchMessage{}, fmt.Errorf("stored patch replacement reserved byte must be 0, got 0x%02X", message[8])
		}
		if message[7] >= StoredPatchCount {
			return PatchMessage{}, fmt.Errorf("stored patch slot must be in 0..%d, got %d", StoredPatchCount-1, message[7])
		}
		return PatchMessage{
			Kind:  ReplaceStoredPatch,
			Slot:  message[7],
			Patch: append([]byte(nil), message[9:9+PatchSize]...),
		}, nil
	default:
		return PatchMessage{}, fmt.Errorf("unsupported Circuit Tracks synth-patch command 0x%02X", message[6])
	}
}

func makeMessage(command byte) []byte {
	return []byte{
		sysexStart,
		novationCircuitTracksHeader[0],
		novationCircuitTracksHeader[1],
		novationCircuitTracksHeader[2],
		novationCircuitTracksHeader[3],
		novationCircuitTracksHeader[4],
		command,
	}
}

func decodeReplacement(message []byte) (SynthPart, []byte, error) {
	if len(message) != replacementMessageSize() {
		return 0, nil, fmt.Errorf("current patch replacement must be %d bytes, got %d", replacementMessageSize(), len(message))
	}
	part := SynthPart(message[7])
	if err := validatePart(part); err != nil {
		return 0, nil, err
	}
	if message[8] != 0 {
		return 0, nil, fmt.Errorf("current patch replacement reserved byte must be 0, got 0x%02X", message[8])
	}
	return part, append([]byte(nil), message[9:9+PatchSize]...), nil
}

func hasHeader(message []byte) bool {
	return len(message) >= 7 &&
		message[1] == novationCircuitTracksHeader[0] &&
		message[2] == novationCircuitTracksHeader[1] &&
		message[3] == novationCircuitTracksHeader[2] &&
		message[4] == novationCircuitTracksHeader[3] &&
		message[5] == novationCircuitTracksHeader[4]
}

func replacementMessageSize() int {
	// F0 + Novation header + command + target/slot + reserved + 340 data + F7.
	return 1 + len(novationCircuitTracksHeader) + 1 + 1 + 1 + PatchSize + 1
}

func validatePart(part SynthPart) error {
	if part != Synth1 && part != Synth2 {
		return fmt.Errorf("synth part must be Synth1 (0) or Synth2 (1), got %d", part)
	}
	return nil
}

func validatePatch(patch []byte) error {
	if len(patch) != PatchSize {
		return fmt.Errorf("Circuit Tracks patch must be exactly %d bytes, got %d", PatchSize, len(patch))
	}
	for index, value := range patch {
		if value > 0x7f {
			return fmt.Errorf("Circuit Tracks patch byte %d is not 7-bit: 0x%02X", index, value)
		}
	}
	return nil
}
