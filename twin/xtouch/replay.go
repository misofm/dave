package xtouch

import (
	"errors"
	"fmt"
	"strings"

	"github.com/misofm/dave/trace"
)

// HostReplay returns a stable reconstruction of host-owned runtime feedback.
// It excludes X-Touch configuration because settings such as the backlight
// saver are not session feedback and may persist on real hardware. Motor
// commands for faders currently marked touched are also omitted.
func (model *Model) HostReplay() (ApplyResult, error) {
	if model == nil {
		return ApplyResult{}, errors.New("X-Touch twin is required")
	}
	messages := make([][]byte, 0, len(buttonDefinitions)+FaderCount+ChannelCount*3+16)
	warnings := make([]string, 0, FaderCount)

	for _, definition := range buttonDefinitions {
		if !definition.LED {
			continue
		}
		velocity := byte(0)
		switch model.leds[definition.Note] {
		case LEDOff:
		case LEDBlink:
			velocity = 1
		case LEDSolid:
			velocity = 0x7f
		default:
			return ApplyResult{}, fmt.Errorf("button %q has invalid LED state %q", definition.Name, model.leds[definition.Note])
		}
		messages = append(messages, []byte{0x90, definition.Note, velocity})
	}
	for index, fader := range model.faders {
		if fader.touched {
			warnings = append(warnings, fmt.Sprintf("motor replay for touched fader %d was omitted", index+1))
			continue
		}
		messages = append(messages, []byte{0xe0 | byte(index), byte(fader.position & 0x7f), byte((fader.position >> 7) & 0x7f)})
	}
	for index, ring := range model.rings {
		mode, err := ringModeByte(ring.mode)
		if err != nil {
			return ApplyResult{}, fmt.Errorf("strip %d: %w", index+1, err)
		}
		value := byte(ring.position&0x0f) | mode<<4
		if ring.centerLED {
			value |= 0x40
		}
		messages = append(messages, []byte{0xb0, byte(0x30 + index), value})
	}
	for index, meter := range model.meters {
		messages = append(messages, []byte{0xd0, byte(index<<4) | byte(meter.level&0x0f)})
		overload := byte(0x0f)
		if meter.overload {
			overload = 0x0e
		}
		messages = append(messages, []byte{0xd0, byte(index<<4) | overload})
	}
	for index, digit := range model.time {
		messages = append(messages, []byte{0xb0, byte(0x40 + 9 - index), digitByte(digit)})
	}
	for index, digit := range model.assign {
		messages = append(messages, []byte{0xb0, byte(0x4a + 1 - index), digitByte(digit)})
	}
	lcd := append([]byte{0xf0, 0x00, 0x00, 0x66, 0x14, 0x12, 0x00}, model.lcd[:]...)
	lcd = append(lcd, 0xf7)
	messages = append(messages, lcd)
	color := []byte{0xf0, 0x00, 0x00, 0x66, 0x14, 0x72}
	for index, value := range model.colors {
		encoded, ok := colorByte(value)
		if !ok {
			return ApplyResult{}, fmt.Errorf("strip %d has invalid color %q", index+1, value)
		}
		color = append(color, encoded)
	}
	color = append(color, 0xf7)
	messages = append(messages, color)

	return ApplyResult{Outbound: messages, Warning: strings.Join(warnings, "; ")}, nil
}

// ReplayHostTrace transactionally rebuilds host-owned state from USB MIDI
// host-to-device frames. Unknown modeled output is rejected so a partial twin
// cannot be mistaken for authoritative replay. Device input and semantic trace
// records are ignored.
func (model *Model) ReplayHostTrace(records []trace.Record) error {
	if model == nil {
		return errors.New("X-Touch twin is required")
	}
	candidate := *model
	var priorNanos int64
	var appliedMilliseconds int64
	err := trace.Replay(records, func(record trace.Record) error {
		if record.AtNanos < priorNanos {
			return errors.New("X-Touch trace time moved backwards")
		}
		// Advance from cumulative logical time. Dividing each individual delta
		// would discard sub-millisecond remainders at every record boundary.
		currentMilliseconds := record.AtNanos / 1_000_000
		deltaMS := currentMilliseconds - appliedMilliseconds
		if deltaMS > int64(^uint(0)>>1) {
			return errors.New("X-Touch trace time delta is too large")
		}
		if _, err := candidate.Advance(int(deltaMS)); err != nil {
			return err
		}
		appliedMilliseconds = currentMilliseconds
		priorNanos = record.AtNanos
		if record.Raw == nil || record.Raw.Direction != trace.HostToDevice {
			return nil
		}
		if record.Raw.Transport != "usb-midi" {
			return fmt.Errorf("unsupported X-Touch trace transport %q", record.Raw.Transport)
		}
		result, err := candidate.ApplyHostMIDI(record.Raw.Data)
		if err != nil {
			return err
		}
		if result.Warning != "" {
			return errors.New(result.Warning)
		}
		return nil
	})
	if err != nil {
		return err
	}
	*model = candidate
	return nil
}

func digitByte(digit digitState) byte {
	value := byte(digit.code & 0x3f)
	if digit.dot {
		value |= 0x40
	}
	return value
}

func ringModeByte(mode RingMode) (byte, error) {
	switch mode {
	case RingSingle:
		return 0, nil
	case RingBoostCut:
		return 1, nil
	case RingWrap:
		return 2, nil
	case RingSpread:
		return 3, nil
	default:
		return 0, fmt.Errorf("invalid ring mode %q", mode)
	}
}

func colorByte(color Color) (byte, bool) {
	for index, candidate := range colors {
		if candidate == color {
			return byte(index), true
		}
	}
	return 0, false
}
