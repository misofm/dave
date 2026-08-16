package protocol

import (
	"bytes"
	"testing"
)

func TestControlChange(t *testing.T) {
	t.Parallel()

	got, err := ControlChange(2, 74, 127)
	if err != nil {
		t.Fatalf("ControlChange() error = %v", err)
	}
	want := []byte{0xb1, 74, 127}
	if !bytes.Equal(got, want) {
		t.Errorf("ControlChange() = % X, want % X", got, want)
	}
}

func TestControlChangeRejectsOutOfRangeValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                     string
		channel, controller, val int
	}{
		{name: "channel below range", channel: 0, controller: 1, val: 1},
		{name: "channel above range", channel: 17, controller: 1, val: 1},
		{name: "controller below range", channel: 1, controller: -1, val: 1},
		{name: "controller above range", channel: 1, controller: 128, val: 1},
		{name: "value below range", channel: 1, controller: 1, val: -1},
		{name: "value above range", channel: 1, controller: 1, val: 128},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ControlChange(tt.channel, tt.controller, tt.val); err == nil {
				t.Fatal("ControlChange() error = nil, want range error")
			}
		})
	}
}

func TestNRPNMessagesPreservesMessageBoundaries(t *testing.T) {
	t.Parallel()

	got, err := NRPNMessages(16, 0x1234, 0x3fff)
	if err != nil {
		t.Fatalf("NRPNMessages() error = %v", err)
	}
	want := [4]Message{
		{0xbf, 99, 0x24},
		{0xbf, 98, 0x34},
		{0xbf, 6, 0x7f},
		{0xbf, 38, 0x7f},
	}
	if got != want {
		t.Errorf("NRPNMessages() = % X, want % X", got, want)
	}
}

func TestNRPNRejectsOutOfRangeValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                      string
		channel, parameter, value int
	}{
		{name: "channel", channel: 0, parameter: 0, value: 0},
		{name: "negative parameter", channel: 1, parameter: -1, value: 0},
		{name: "large parameter", channel: 1, parameter: 0x4000, value: 0},
		{name: "negative value", channel: 1, parameter: 0, value: -1},
		{name: "large value", channel: 1, parameter: 0, value: 0x4000},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NRPNMessages(tt.channel, tt.parameter, tt.value); err == nil {
				t.Fatal("NRPNMessages() error = nil, want range error")
			}
		})
	}
}
