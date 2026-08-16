// Package protocol contains pure codecs for common MIDI 1.0 messages.
package protocol

import "fmt"

const (
	// MinChannel and MaxChannel are the one-based MIDI channel numbers used by
	// this package. MIDI wire status nibbles remain zero-based.
	MinChannel = 1
	MaxChannel = 16

	min7Bit  = 0
	max7Bit  = 0x7f
	max14Bit = 0x3fff
)

// Message is one complete MIDI 1.0 channel-voice message. Keeping message
// boundaries in the type prevents a sequence from becoming one invalid,
// oversized MIDI message at an adapter boundary.
type Message [3]byte

// ControlChange encodes one MIDI 1.0 Control Change channel message.
//
// Channel is one-based (1 through 16); controller and value are 7-bit values.
func ControlChange(channel, controller, value int) ([]byte, error) {
	if err := validateChannel(channel); err != nil {
		return nil, err
	}
	if err := validate7Bit("controller", controller); err != nil {
		return nil, err
	}
	if err := validate7Bit("value", value); err != nil {
		return nil, err
	}

	return []byte{0xb0 | byte(channel-1), byte(controller), byte(value)}, nil
}

// NRPNMessages encodes a complete 14-bit Non-Registered Parameter Number
// write as
// four Control Change messages: NRPN MSB (99), NRPN LSB (98), Data Entry MSB
// (6), then Data Entry LSB (38).
//
// The function deliberately always emits both Data Entry bytes. This makes
// the on-wire value unambiguous and supports the whole 14-bit MIDI range.
// Callers that need device-specific selection or nulling behavior should add
// it in their device adapter rather than silently changing this primitive.
func NRPNMessages(channel, parameter, value int) ([4]Message, error) {
	if err := validateChannel(channel); err != nil {
		return [4]Message{}, err
	}
	if parameter < 0 || parameter > max14Bit {
		return [4]Message{}, fmt.Errorf("NRPN parameter must be in 0..%d, got %d", max14Bit, parameter)
	}
	if value < 0 || value > max14Bit {
		return [4]Message{}, fmt.Errorf("NRPN value must be in 0..%d, got %d", max14Bit, value)
	}

	status := 0xb0 | byte(channel-1)
	return [4]Message{
		{status, 99, byte(parameter >> 7)},
		{status, 98, byte(parameter & max7Bit)},
		{status, 6, byte(value >> 7)},
		{status, 38, byte(value & max7Bit)},
	}, nil
}

func validateChannel(channel int) error {
	if channel < MinChannel || channel > MaxChannel {
		return fmt.Errorf("MIDI channel must be in %d..%d, got %d", MinChannel, MaxChannel, channel)
	}
	return nil
}

func validate7Bit(name string, value int) error {
	if value < min7Bit || value > max7Bit {
		return fmt.Errorf("%s must be a 7-bit value in 0..%d, got %d", name, max7Bit, value)
	}
	return nil
}
