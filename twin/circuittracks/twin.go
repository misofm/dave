// Package circuittracks is a deterministic in-memory twin for the documented
// Circuit Tracks Synth 1 and Synth 2 current 340-byte edit buffers only.
package circuittracks

import (
	"errors"
	"fmt"
	"time"

	codec "github.com/misofm/dave/device/circuittracks"
	"github.com/misofm/dave/trace"
)

type Config struct {
	// MinimumSpacing is checked against caller-supplied logical time. Zero
	// disables the check; a negative duration is invalid.
	MinimumSpacing time.Duration
}

func DefaultConfig() Config {
	return Config{MinimumSpacing: codec.MinimumInterMessageSpacing}
}

type Twin struct {
	patches  [2][]byte
	config   Config
	hasPrior bool
	priorAt  time.Duration
}

// New creates a twin with two validated edit buffers. Inputs are copied.
func New(config Config, synth1, synth2 []byte) (*Twin, error) {
	if config.MinimumSpacing < 0 {
		return nil, errors.New("Circuit Tracks twin minimum spacing must not be negative")
	}
	if err := validatePatch(codec.Synth1, synth1); err != nil {
		return nil, fmt.Errorf("initial Synth1 patch: %w", err)
	}
	if err := validatePatch(codec.Synth2, synth2); err != nil {
		return nil, fmt.Errorf("initial Synth2 patch: %w", err)
	}
	return &Twin{patches: [2][]byte{copyBytes(synth1), copyBytes(synth2)}, config: config}, nil
}

// Apply processes one host-to-device SysEx frame at logical time at. It may
// return a single device response frame for a current-patch request.
func (t *Twin) Apply(at time.Duration, frame []byte) ([][]byte, error) {
	if t == nil {
		return nil, errors.New("Circuit Tracks twin is required")
	}
	if at < 0 {
		return nil, errors.New("Circuit Tracks twin logical time must be nonnegative")
	}
	if t.hasPrior && at < t.priorAt {
		return nil, fmt.Errorf("Circuit Tracks twin logical time moved backwards from %s to %s", t.priorAt, at)
	}
	if t.hasPrior && at-t.priorAt < t.config.MinimumSpacing {
		return nil, fmt.Errorf("Circuit Tracks twin pacing violation: %s elapsed, require at least %s", at-t.priorAt, t.config.MinimumSpacing)
	}
	message, err := codec.DecodePatchMessage(frame)
	if err != nil {
		return nil, err
	}
	switch message.Kind {
	case codec.CurrentPatchDumpRequest:
		response, err := codec.EncodeReplaceCurrentPatch(message.Part, t.patches[int(message.Part)])
		if err != nil {
			return nil, err
		}
		t.advance(at)
		return [][]byte{response}, nil
	case codec.ReplaceCurrentPatch:
		t.patches[int(message.Part)] = copyBytes(message.Patch)
		t.advance(at)
		return nil, nil
	case codec.ReplaceStoredPatch:
		return nil, errors.New("Circuit Tracks twin does not support stored patch writes")
	default:
		return nil, fmt.Errorf("unsupported Circuit Tracks twin message kind %d", message.Kind)
	}
}

func (t *Twin) advance(at time.Duration) {
	t.hasPrior = true
	t.priorAt = at
}

// Patch returns an independent copy of the selected current edit buffer.
func (t *Twin) Patch(part codec.SynthPart) ([]byte, error) {
	if t == nil {
		return nil, errors.New("Circuit Tracks twin is required")
	}
	if part != codec.Synth1 && part != codec.Synth2 {
		return nil, fmt.Errorf("unknown Circuit Tracks synth part %d", part)
	}
	return copyBytes(t.patches[int(part)]), nil
}

// Reconnect resets only session-local pacing. Current edit buffers persist,
// matching a deterministic in-memory reconnect rather than factory reset.
func (t *Twin) Reconnect() {
	if t == nil {
		return
	}
	t.hasPrior = false
	t.priorAt = 0
}

// ReplayAuthoritative applies device-to-host raw USB MIDI replace-current
// frames from a validated trace. Semantic records and host output are ignored;
// this lets a reconnect restore its state from an authoritative capture.
func (t *Twin) ReplayAuthoritative(records []trace.Record) error {
	if t == nil {
		return errors.New("Circuit Tracks twin is required")
	}
	next := [2][]byte{copyBytes(t.patches[0]), copyBytes(t.patches[1])}
	err := trace.Replay(records, func(record trace.Record) error {
		if record.Raw == nil || record.Raw.Transport != "usb-midi" || record.Raw.Direction != trace.DeviceToHost {
			return nil
		}
		message, err := codec.DecodePatchMessage(record.Raw.Data)
		if err != nil {
			return err
		}
		if message.Kind != codec.ReplaceCurrentPatch {
			return fmt.Errorf("authoritative Circuit Tracks frame must be replace-current, got %d", message.Kind)
		}
		next[int(message.Part)] = copyBytes(message.Patch)
		return nil
	})
	if err != nil {
		return err
	}
	t.patches = next
	return nil
}

func validatePatch(part codec.SynthPart, patch []byte) error {
	_, err := codec.EncodeReplaceCurrentPatch(part, patch)
	return err
}

func copyBytes(input []byte) []byte {
	return append([]byte(nil), input...)
}
