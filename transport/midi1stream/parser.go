// Package midi1stream reassembles bounded MIDI 1.0 byte streams into logical
// short messages and complete SysEx frames. It is transport-independent and
// deliberately has no device I/O.
package midi1stream

import (
	"errors"
	"fmt"
)

const (
	MaxMessageBytes    = 64 << 10
	MaxMessagesPerPush = 4096
)

var (
	ErrMessageTooLarge = errors.New("MIDI message exceeds configured maximum")
	ErrOutputLimit     = errors.New("MIDI parser output exceeds configured maximum")
)

// Config sets bounds for untrusted byte streams. Zero values select safe
// defaults; values above the package limits are rejected.
type Config struct {
	MaxMessageBytes    int
	MaxMessagesPerPush int
}

// Parser is stateful across packet boundaries. It is not safe for concurrent
// use; the CoreMIDI adapter serializes calls before invoking it.
type Parser struct {
	maxMessageBytes    int
	maxMessagesPerPush int

	runningStatus byte
	short         []byte
	shortNeed     int
	sysex         []byte
}

func New(config Config) (*Parser, error) {
	if config.MaxMessageBytes == 0 {
		config.MaxMessageBytes = MaxMessageBytes
	}
	if config.MaxMessagesPerPush == 0 {
		config.MaxMessagesPerPush = MaxMessagesPerPush
	}
	if config.MaxMessageBytes < 3 || config.MaxMessageBytes > MaxMessageBytes {
		return nil, fmt.Errorf("maximum MIDI message size must be in 3..%d", MaxMessageBytes)
	}
	if config.MaxMessagesPerPush <= 0 || config.MaxMessagesPerPush > MaxMessagesPerPush {
		return nil, fmt.Errorf("maximum messages per push must be in 1..%d", MaxMessagesPerPush)
	}
	return &Parser{maxMessageBytes: config.MaxMessageBytes, maxMessagesPerPush: config.MaxMessagesPerPush}, nil
}

// Reset discards running status and every partial message. A transport uses
// this at an explicit query boundary so a SysEx frame that began before the
// request cannot complete afterward and masquerade as its response.
func (p *Parser) Reset() error {
	if p == nil {
		return errors.New("MIDI parser is required")
	}
	p.resetSysEx()
	return nil
}

// Push accepts one arbitrary MIDI byte packet. Realtime messages are emitted
// independently and never disturb running status, partial short messages, or
// an in-progress SysEx frame.
func (p *Parser) Push(packet []byte) ([][]byte, error) {
	if p == nil {
		return nil, errors.New("MIDI parser is required")
	}
	result := make([][]byte, 0)
	emit := func(message []byte) error {
		if len(result) >= p.maxMessagesPerPush {
			return ErrOutputLimit
		}
		result = append(result, append([]byte(nil), message...))
		return nil
	}

	for _, value := range packet {
		if isRealtime(value) {
			if err := emit([]byte{value}); err != nil {
				return result, err
			}
			continue
		}
		if len(p.sysex) > 0 {
			if value == 0xf7 {
				if len(p.sysex) >= p.maxMessageBytes {
					p.resetSysEx()
					return result, ErrMessageTooLarge
				}
				p.sysex = append(p.sysex, value)
				complete := p.sysex
				p.sysex = nil
				if err := emit(complete); err != nil {
					return result, err
				}
				continue
			}
			if value < 0x80 {
				if len(p.sysex) >= p.maxMessageBytes {
					p.resetSysEx()
					return result, ErrMessageTooLarge
				}
				p.sysex = append(p.sysex, value)
				continue
			}
			// A non-realtime status inside SysEx terminates the malformed SysEx
			// without emitting it, then starts the new status normally.
			p.resetSysEx()
		}

		if value >= 0x80 {
			if err := p.status(value, emit); err != nil {
				return result, err
			}
			continue
		}
		if err := p.data(value, emit); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (p *Parser) status(status byte, emit func([]byte) error) error {
	p.short = nil
	p.shortNeed = 0
	if status == 0xf0 {
		p.runningStatus = 0
		p.sysex = []byte{status}
		return nil
	}
	if status == 0xf7 {
		// Stray EOX has no partial SysEx to complete. It is still a valid
		// system-common byte and is preserved as a standalone message.
		p.runningStatus = 0
		return emit([]byte{status})
	}
	need := statusDataBytes(status)
	if need < 0 {
		// Undefined system-common statuses cannot have a meaningful running
		// status. Preserve the byte so a trace never silently invents data.
		p.runningStatus = 0
		return emit([]byte{status})
	}
	if need == 0 {
		if status < 0xf8 {
			p.runningStatus = 0
		}
		return emit([]byte{status})
	}
	p.short = []byte{status}
	p.shortNeed = need
	if isChannelStatus(status) {
		p.runningStatus = status
	} else {
		p.runningStatus = 0
	}
	return nil
}

func (p *Parser) data(value byte, emit func([]byte) error) error {
	if len(p.short) == 0 {
		if p.runningStatus == 0 {
			// Data bytes without a status are not a complete MIDI message.
			return nil
		}
		p.short = []byte{p.runningStatus}
		p.shortNeed = statusDataBytes(p.runningStatus)
	}
	p.short = append(p.short, value)
	if len(p.short)-1 < p.shortNeed {
		return nil
	}
	complete := p.short
	p.short = nil
	p.shortNeed = 0
	// Clear completion state before emit. If an output bound rejects this
	// message, the next data byte must start a fresh running-status message,
	// never append to a stale complete frame.
	return emit(complete)
}

func (p *Parser) resetSysEx() {
	p.sysex = nil
	p.short = nil
	p.shortNeed = 0
	p.runningStatus = 0
}

func isRealtime(value byte) bool { return value >= 0xf8 }

func isChannelStatus(status byte) bool { return status >= 0x80 && status <= 0xef }

func statusDataBytes(status byte) int {
	switch {
	case status >= 0x80 && status <= 0xbf:
		return 2
	case status >= 0xc0 && status <= 0xdf:
		return 1
	case status >= 0xe0 && status <= 0xef:
		return 2
	}
	switch status {
	case 0xf1, 0xf3:
		return 1
	case 0xf2:
		return 2
	case 0xf6:
		return 0
	case 0xf4, 0xf5:
		return -1
	default:
		return -1
	}
}
