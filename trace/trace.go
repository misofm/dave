// Package trace defines a strict, bounded NDJSON trace contract for replaying
// semantic intent and raw transport frames without conflating the two.
package trace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/misofm/dave/internal/strictjson"
)

const (
	SchemaV0Alpha1  = "urn:dave:trace:v0alpha1"
	SemanticType    = "semantic"
	RawFrameType    = "raw-frame"
	MaxLineBytes    = 1 << 20
	MaxPayloadBytes = 64 << 10
	MaxTraceBytes   = 64 << 20
	MaxRecords      = 65_536
)

type Direction string

const (
	HostToDevice Direction = "out"
	DeviceToHost Direction = "in"
)

// Record is exactly one semantic record or one raw transport frame. AtNanos is
// logical, relative time; no API in this package sleeps or reads a clock.
type Record struct {
	Schema     string            `json:"schema"`
	Type       string            `json:"type"`
	Sequence   uint64            `json:"sequence"`
	AtNanos    int64             `json:"atNanos"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	Redactions []string          `json:"redactions,omitempty"`
	Semantic   *Semantic         `json:"semantic,omitempty"`
	Raw        *RawFrame         `json:"raw,omitempty"`
}

type Semantic struct {
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
}

type RawFrame struct {
	Transport string    `json:"transport"`
	Direction Direction `json:"direction"`
	Data      []byte    `json:"data"`
}

func (r Record) Validate() error {
	if r.Schema != SchemaV0Alpha1 {
		return fmt.Errorf("trace schema must be %q", SchemaV0Alpha1)
	}
	if r.AtNanos < 0 {
		return errors.New("trace relative timestamp must be nonnegative")
	}
	if (r.Semantic != nil) == (r.Raw != nil) {
		return errors.New("trace record must contain exactly one of semantic or raw")
	}
	switch r.Type {
	case SemanticType:
		if r.Semantic == nil {
			return errors.New("semantic trace record requires semantic payload")
		}
		if r.Raw != nil {
			return errors.New("semantic trace record may not contain raw frame")
		}
		if r.Semantic.Kind == "" || len(r.Semantic.Data) > MaxPayloadBytes || !json.Valid(r.Semantic.Data) {
			return errors.New("semantic kind and valid JSON data are required")
		}
		if err := strictjson.Validate(r.Semantic.Data); err != nil {
			return fmt.Errorf("semantic data: %w", err)
		}
	case RawFrameType:
		if r.Raw == nil {
			return errors.New("raw-frame trace record requires raw payload")
		}
		if r.Semantic != nil {
			return errors.New("raw-frame trace record may not contain semantic payload")
		}
		if r.Raw.Transport == "" || len(r.Raw.Data) == 0 || len(r.Raw.Data) > MaxPayloadBytes {
			return errors.New("raw frame transport and data are required")
		}
		if r.Raw.Direction != HostToDevice && r.Raw.Direction != DeviceToHost {
			return fmt.Errorf("unknown raw frame direction %q", r.Raw.Direction)
		}
	default:
		return fmt.Errorf("unknown trace record type %q", r.Type)
	}
	return validateMetadata(r.Metadata, r.Redactions)
}

func validateMetadata(metadata map[string]string, redactions []string) error {
	if len(metadata) > 128 || len(redactions) > 128 {
		return errors.New("trace metadata and redactions may not exceed 128 entries")
	}
	for key, value := range metadata {
		if key == "" || len(key) > 256 || len(value) > 4096 {
			return errors.New("trace metadata key/value is invalid or too large")
		}
	}
	seen := make(map[string]struct{}, len(redactions))
	for _, key := range redactions {
		if key == "" {
			return errors.New("redaction key is required")
		}
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("duplicate redaction key %q", key)
		}
		seen[key] = struct{}{}
		if value, exists := metadata[key]; exists && value != "[redacted]" {
			return fmt.Errorf("redacted metadata %q must use [redacted] value", key)
		}
	}
	return nil
}

// Validate checks replay-wide ordering requirements.
func Validate(records []Record) error {
	return validateWithin(records, MaxTraceBytes)
}

func validateWithin(records []Record, maxBytes int) error {
	if len(records) > MaxRecords {
		return fmt.Errorf("trace may not exceed %d records", MaxRecords)
	}
	var previous uint64
	totalBytes := 0
	for index, record := range records {
		if err := record.Validate(); err != nil {
			return fmt.Errorf("trace record %d: %w", index, err)
		}
		if index > 0 && record.Sequence <= previous {
			return fmt.Errorf("trace record %d sequence %d is not greater than previous %d", index, record.Sequence, previous)
		}
		previous = record.Sequence
		document, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("trace record %d: encode size: %w", index, err)
		}
		if len(document) > MaxLineBytes {
			return fmt.Errorf("trace record %d exceeds maximum encoded size of %d bytes", index, MaxLineBytes)
		}
		totalBytes += len(document) + 1
		if totalBytes > maxBytes {
			return fmt.Errorf("trace exceeds maximum size of %d bytes", maxBytes)
		}
	}
	return nil
}

// DecodeNDJSON reads newline-delimited records with strict JSON structure.
func DecodeNDJSON(reader io.Reader) ([]Record, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), MaxLineBytes+1)
	var records []Record
	line := 0
	totalBytes := 0
	for scanner.Scan() {
		line++
		document := scanner.Bytes()
		totalBytes += len(document) + 1
		if totalBytes > MaxTraceBytes {
			return nil, fmt.Errorf("trace exceeds maximum size of %d bytes", MaxTraceBytes)
		}
		if line > MaxRecords {
			return nil, fmt.Errorf("trace exceeds maximum record count of %d", MaxRecords)
		}
		if len(bytes.TrimSpace(document)) == 0 {
			return nil, fmt.Errorf("trace line %d is blank", line)
		}
		if len(document) > MaxLineBytes {
			return nil, fmt.Errorf("trace line %d exceeds maximum size of %d bytes", line, MaxLineBytes)
		}
		if err := strictjson.Validate(document); err != nil {
			return nil, fmt.Errorf("trace line %d: %w", line, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(document))
		decoder.DisallowUnknownFields()
		var record Record
		if err := decoder.Decode(&record); err != nil {
			return nil, fmt.Errorf("trace line %d: %w", line, err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("trace decode: %w", err)
	}
	if err := Validate(records); err != nil {
		return nil, err
	}
	return records, nil
}

// EncodeNDJSON validates records then emits canonical one-record-per-line
// JSON. encoding/json sorts metadata keys, making output deterministic.
func EncodeNDJSON(writer io.Writer, records []Record) error {
	if err := Validate(records); err != nil {
		return err
	}
	totalBytes := 0
	for _, record := range records {
		document, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if len(document) > MaxLineBytes {
			return fmt.Errorf("encoded trace record exceeds maximum size of %d bytes", MaxLineBytes)
		}
		totalBytes += len(document) + 1
		if totalBytes > MaxTraceBytes {
			return fmt.Errorf("encoded trace exceeds maximum size of %d bytes", MaxTraceBytes)
		}
		if _, err := writer.Write(append(document, '\n')); err != nil {
			return err
		}
	}
	return nil
}

// Replay validates and passes independently copied records to apply in their
// trace order. It is deterministic and deliberately has no timing side effect.
func Replay(records []Record, apply func(Record) error) error {
	return replayWithin(records, MaxTraceBytes, apply)
}

func replayWithin(records []Record, maxBytes int, apply func(Record) error) error {
	if apply == nil {
		return errors.New("trace replay apply function is required")
	}
	if err := validateWithin(records, maxBytes); err != nil {
		return err
	}
	for _, record := range records {
		if err := apply(clone(record)); err != nil {
			return fmt.Errorf("trace replay sequence %d: %w", record.Sequence, err)
		}
	}
	return nil
}

func clone(record Record) Record {
	cloned := record
	if record.Metadata != nil {
		cloned.Metadata = make(map[string]string, len(record.Metadata))
		for key, value := range record.Metadata {
			cloned.Metadata[key] = value
		}
	}
	cloned.Redactions = append([]string(nil), record.Redactions...)
	if record.Semantic != nil {
		semantic := *record.Semantic
		semantic.Data = append(json.RawMessage(nil), record.Semantic.Data...)
		cloned.Semantic = &semantic
	}
	if record.Raw != nil {
		raw := *record.Raw
		raw.Data = append([]byte(nil), record.Raw.Data...)
		cloned.Raw = &raw
	}
	return cloned
}

// CanonicalMetadata returns an ordered copy for callers that need to render
// metadata without trusting map iteration order.
func CanonicalMetadata(metadata map[string]string) [][2]string {
	keys := make([]string, 0, len(metadata))
	for key := range metadata {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([][2]string, len(keys))
	for index, key := range keys {
		result[index] = [2]string{key, metadata[key]}
	}
	return result
}
