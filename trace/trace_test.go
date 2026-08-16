package trace

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestNDJSONGoldenRoundTrip(t *testing.T) {
	records := []Record{
		{Schema: SchemaV0Alpha1, Type: SemanticType, Sequence: 1, AtNanos: 0, Metadata: map[string]string{"serial": "[redacted]", "model": "Circuit Tracks"}, Redactions: []string{"serial"}, Semantic: &Semantic{Kind: "request.planned", Data: []byte(`{"target":"synth.filter.frequency"}`)}},
		{Schema: SchemaV0Alpha1, Type: RawFrameType, Sequence: 2, AtNanos: 20_000_000, Raw: &RawFrame{Transport: "usb-midi", Direction: HostToDevice, Data: []byte{0xf0, 0x01, 0xf7}}},
	}
	var encoded bytes.Buffer
	if err := EncodeNDJSON(&encoded, records); err != nil {
		t.Fatalf("EncodeNDJSON() error = %v", err)
	}
	want := "{\"schema\":\"urn:dave:trace:v0alpha1\",\"type\":\"semantic\",\"sequence\":1,\"atNanos\":0,\"metadata\":{\"model\":\"Circuit Tracks\",\"serial\":\"[redacted]\"},\"redactions\":[\"serial\"],\"semantic\":{\"kind\":\"request.planned\",\"data\":{\"target\":\"synth.filter.frequency\"}}}\n" +
		"{\"schema\":\"urn:dave:trace:v0alpha1\",\"type\":\"raw-frame\",\"sequence\":2,\"atNanos\":20000000,\"raw\":{\"transport\":\"usb-midi\",\"direction\":\"out\",\"data\":\"8AH3\"}}\n"
	if encoded.String() != want {
		t.Fatalf("encoded = %q\nwant = %q", encoded.String(), want)
	}
	decoded, err := DecodeNDJSON(&encoded)
	if err != nil {
		t.Fatalf("DecodeNDJSON() error = %v", err)
	}
	if len(decoded) != 2 || decoded[1].Raw.Direction != HostToDevice || !bytes.Equal(decoded[1].Raw.Data, records[1].Raw.Data) {
		t.Fatalf("decoded = %#v", decoded)
	}
}

func TestDecodeRejectsUnsafeNDJSON(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"duplicate key", `{"schema":"urn:dave:trace:v0alpha1","schema":"urn:dave:trace:v0alpha1"}` + "\n", "duplicate object key"},
		{"unknown field", `{"schema":"urn:dave:trace:v0alpha1","type":"semantic","sequence":1,"atNanos":0,"semantic":{"kind":"x","data":null},"extra":true}` + "\n", "unknown field"},
		{"nonmonotonic sequence", validSemantic(2, 0) + "\n" + validSemantic(1, 1) + "\n", "not greater"},
		{"negative time", validSemantic(1, -1) + "\n", "nonnegative"},
		{"mixed payloads", `{"schema":"urn:dave:trace:v0alpha1","type":"semantic","sequence":1,"atNanos":0,"semantic":{"kind":"x","data":null},"raw":{"transport":"usb-midi","direction":"in","data":"AA=="}}` + "\n", "exactly one"},
		{"bad redaction", `{"schema":"urn:dave:trace:v0alpha1","type":"semantic","sequence":1,"atNanos":0,"metadata":{"serial":"real"},"redactions":["serial"],"semantic":{"kind":"x","data":null}}` + "\n", "must use [redacted]"},
		{"duplicate semantic data", `{"schema":"urn:dave:trace:v0alpha1","type":"semantic","sequence":1,"atNanos":0,"semantic":{"kind":"x","data":{"value":1,"value":2}}}` + "\n", "duplicate object key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeNDJSON(strings.NewReader(tt.input))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("DecodeNDJSON() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestValidateRejectsTooManyRecords(t *testing.T) {
	records := make([]Record, MaxRecords+1)
	if err := Validate(records); err == nil || !strings.Contains(err.Error(), "record") {
		t.Fatalf("Validate error = %v", err)
	}
}

func TestValidateRejectsTotalSizeBeforeReplay(t *testing.T) {
	records := []Record{
		{Schema: SchemaV0Alpha1, Type: RawFrameType, Sequence: 1, Raw: &RawFrame{Transport: "usb-midi", Direction: DeviceToHost, Data: []byte{1, 2, 3}}},
		{Schema: SchemaV0Alpha1, Type: RawFrameType, Sequence: 2, Raw: &RawFrame{Transport: "usb-midi", Direction: DeviceToHost, Data: []byte{4, 5, 6}}},
	}
	first, err := json.Marshal(records[0])
	if err != nil {
		t.Fatal(err)
	}
	limit := len(first) + 1
	if err := validateWithin(records, limit); err == nil || !strings.Contains(err.Error(), "maximum size") {
		t.Fatalf("validateWithin error = %v", err)
	}
	called := false
	if err := replayWithin(records, limit, func(Record) error { called = true; return nil }); err == nil {
		t.Fatal("replayWithin accepted oversized trace")
	}
	if called {
		t.Fatal("oversized replay invoked callback before rejection")
	}
}

func TestReplayIsOrderedAndAliasingSafe(t *testing.T) {
	records := []Record{
		{Schema: SchemaV0Alpha1, Type: RawFrameType, Sequence: 7, AtNanos: 0, Raw: &RawFrame{Transport: "usb-midi", Direction: HostToDevice, Data: []byte{1}}},
		{Schema: SchemaV0Alpha1, Type: RawFrameType, Sequence: 9, AtNanos: 1, Raw: &RawFrame{Transport: "usb-midi", Direction: DeviceToHost, Data: []byte{2}}},
	}
	var sequences []uint64
	err := Replay(records, func(record Record) error {
		sequences = append(sequences, record.Sequence)
		record.Raw.Data[0] = 99
		return nil
	})
	if err != nil {
		t.Fatalf("Replay() error = %v", err)
	}
	if !bytes.Equal(records[0].Raw.Data, []byte{1}) || len(sequences) != 2 || sequences[0] != 7 || sequences[1] != 9 {
		t.Fatalf("records or sequences mutated: %#v %#v", records, sequences)
	}
	stop := errors.New("stop")
	if err := Replay(records, func(Record) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("Replay() error = %v, want stop", err)
	}
}

func FuzzDecodeNDJSON(f *testing.F) {
	f.Add([]byte(validSemantic(1, 0) + "\n"))
	f.Add([]byte(`{"schema":"urn:dave:trace:v0alpha1","type":"raw-frame"}` + "\n"))
	f.Fuzz(func(t *testing.T, document []byte) {
		_, _ = DecodeNDJSON(bytes.NewReader(document))
	})
}

func validSemantic(sequence uint64, atNanos int64) string {
	return `{"schema":"urn:dave:trace:v0alpha1","type":"semantic","sequence":` + formatUint(sequence) + `,"atNanos":` + formatInt(atNanos) + `,"semantic":{"kind":"x","data":null}}`
}

func formatUint(value uint64) string { return strconv.FormatUint(value, 10) }
func formatInt(value int64) string   { return strconv.FormatInt(value, 10) }
