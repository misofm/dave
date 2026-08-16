// Package take5 is a deterministic in-memory responder for the documented
// Take 5 current edit-buffer dump request/reply only. It performs no MIDI I/O
// and intentionally does not model dump writes, stored programs, or globals.
package take5

import (
	"errors"
	"fmt"

	codec "github.com/misofm/dave/device/take5"
	"github.com/misofm/dave/trace"
)

type Twin struct{ packed []byte }

// New creates an edit-buffer twin from exactly the documented packed dump
// payload. Input is copied; no undocumented parameter interpretation occurs.
func New(packed []byte) (*Twin, error) {
	if _, err := codec.EncodeEditBufferDataDump(packed); err != nil {
		return nil, fmt.Errorf("initial Take 5 edit buffer: %w", err)
	}
	return &Twin{packed: append([]byte(nil), packed...)}, nil
}

// Apply accepts only a host request for the current edit buffer and returns the
// documented device response. Sending data dumps as writes is deliberately
// disabled pending hardware-backed safety evidence; V2 does not specify exact
// received-frame write semantics on pp. 15-16.
func (t *Twin) Apply(frame []byte) ([][]byte, error) {
	if t == nil {
		return nil, errors.New("Take 5 twin is required")
	}
	message, err := codec.DecodeDumpMessage(frame)
	if err != nil {
		return nil, err
	}
	if message.Kind != codec.RequestEditBufferDump {
		return nil, fmt.Errorf("Take 5 twin accepts only edit-buffer requests, got dump kind %d", message.Kind)
	}
	response, err := codec.EncodeEditBufferDataDump(t.packed)
	if err != nil {
		return nil, err
	}
	return [][]byte{response}, nil
}

// EditBufferPacked returns an independent copy of the documented packed form.
func (t *Twin) EditBufferPacked() ([]byte, error) {
	if t == nil {
		return nil, errors.New("Take 5 twin is required")
	}
	return append([]byte(nil), t.packed...), nil
}

// ReplayAuthoritative restores only from validated device-to-host edit-buffer
// dumps in a trace. Program/global frames are deliberately not replayed.
func (t *Twin) ReplayAuthoritative(records []trace.Record) error {
	if t == nil {
		return errors.New("Take 5 twin is required")
	}
	next := append([]byte(nil), t.packed...)
	err := trace.Replay(records, func(record trace.Record) error {
		if record.Raw == nil || record.Raw.Direction != trace.DeviceToHost || record.Raw.Transport != "usb-midi" {
			return nil
		}
		message, err := codec.DecodeDumpMessage(record.Raw.Data)
		if err != nil {
			return err
		}
		if message.Kind != codec.EditBufferDataDump {
			return fmt.Errorf("authoritative Take 5 frame must be an edit-buffer dump, got %d", message.Kind)
		}
		next = append(next[:0], message.Packed...)
		return nil
	})
	if err != nil {
		return err
	}
	t.packed = next
	return nil
}
