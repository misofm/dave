package xtouch

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/misofm/dave/trace"
)

func TestHostReplayRoundTripsRuntimeFeedback(t *testing.T) {
	source := NewModel("V1.25")
	frames := [][]byte{
		{0x90, 0x10, 0x7f},
		{0xe1, 0x23, 0x45},
		{0xb0, 0x32, 0x65},
		{0xd0, 0x2b},
		{0xd0, 0x2e},
		{0xb0, 0x40, 0x71},
		{0xf0, 0x00, 0x00, 0x66, 0x14, 0x12, 0x00, 'B', 'a', 's', 's', ' ', ' ', ' ', 0xf7},
		{0xf0, 0x00, 0x00, 0x66, 0x14, 0x72, 1, 2, 3, 4, 5, 6, 7, 0, 0xf7},
	}
	for _, frame := range frames {
		if _, err := source.ApplyHostMIDI(frame); err != nil {
			t.Fatal(err)
		}
	}
	replay, err := source.HostReplay()
	if err != nil {
		t.Fatal(err)
	}
	target := NewModel("V1.25")
	for _, frame := range replay.Outbound {
		if _, err := target.ApplyHostMIDI(frame); err != nil {
			t.Fatalf("replay frame % x: %v", frame, err)
		}
	}
	want, got := source.Snapshot(), target.Snapshot()
	if !reflect.DeepEqual(want.Strips, got.Strips) || !reflect.DeepEqual(want.Buttons, got.Buttons) || !reflect.DeepEqual(want.Time, got.Time) || !reflect.DeepEqual(want.Assignment, got.Assignment) {
		t.Fatalf("replayed runtime state differs\nwant: %#v\ngot:  %#v", want, got)
	}
}

func TestHostReplayOmitsTouchedFaderMotor(t *testing.T) {
	model := NewModel("V1.25")
	if _, err := model.FaderTouch(0, true); err != nil {
		t.Fatal(err)
	}
	result, err := model.HostReplay()
	if err != nil {
		t.Fatal(err)
	}
	if result.Warning == "" {
		t.Fatal("missing touched-fader warning")
	}
	for _, frame := range result.Outbound {
		if len(frame) == 3 && frame[0] == 0xe0 {
			t.Fatalf("replay contains touched fader motor frame % x", frame)
		}
	}
}

func TestReplayHostTraceIsTransactionalAndCopies(t *testing.T) {
	model := NewModel("V1.25")
	records := []trace.Record{
		rawRecord(1, 0, []byte{0x90, 0x10, 0x7f}),
		rawRecord(2, 1_000_000, []byte{0xf0, 0x00, 0x00, 0x66, 0x14, 0x18, 0x00, 0xf7}),
	}
	before := model.Snapshot()
	if err := model.ReplayHostTrace(records); err == nil {
		t.Fatal("firmware trace was accepted")
	}
	if !reflect.DeepEqual(before, model.Snapshot()) {
		t.Fatal("failed trace partially mutated twin")
	}

	records = records[:1]
	if err := model.ReplayHostTrace(records); err != nil {
		t.Fatal(err)
	}
	records[0].Raw.Data[2] = 0
	if model.Snapshot().Buttons["channel.1.mute"].LED != LEDSolid {
		t.Fatal("trace input aliases twin state")
	}
}

func TestReplayHostTracePreservesSubMillisecondRemainders(t *testing.T) {
	fragmented := []trace.Record{rawRecord(1, 0, []byte{0xd0, 0x0a})}
	for index := 1; index <= 600; index++ {
		fragmented = append(fragmented, semanticRecord(uint64(index+1), int64(index)*500_000))
	}
	coarse := []trace.Record{
		rawRecord(1, 0, []byte{0xd0, 0x0a}),
		semanticRecord(2, 300_000_000),
	}
	fragmentedModel := NewModel("V1.25")
	if err := fragmentedModel.ReplayHostTrace(fragmented); err != nil {
		t.Fatal(err)
	}
	coarseModel := NewModel("V1.25")
	if err := coarseModel.ReplayHostTrace(coarse); err != nil {
		t.Fatal(err)
	}
	want := coarseModel.Snapshot().Strips[0].Meter.Level
	if got := fragmentedModel.Snapshot().Strips[0].Meter.Level; got != want || got != 9 {
		t.Fatalf("fragmented meter level = %d, coarse = %d", got, want)
	}
}

func TestApplyHostMIDIRejectsUnsafeInput(t *testing.T) {
	model := NewModel("V1.25")
	for name, frame := range map[string][]byte{
		"oversized":         make([]byte, MaxMIDIMessageBytes+1),
		"missing status":    {0x01, 0x02, 0x03},
		"non-7-bit data":    {0x90, 0x10, 0x80},
		"wrong LED channel": {0x91, 0x10, 0x7f},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := model.ApplyHostMIDI(frame); err == nil {
				t.Fatal("ApplyHostMIDI succeeded")
			}
		})
	}
}

func rawRecord(sequence uint64, atNanos int64, data []byte) trace.Record {
	return trace.Record{
		Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: sequence, AtNanos: atNanos,
		Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.HostToDevice, Data: append([]byte(nil), data...)},
	}
}

func semanticRecord(sequence uint64, atNanos int64) trace.Record {
	return trace.Record{
		Schema: trace.SchemaV0Alpha1, Type: trace.SemanticType, Sequence: sequence, AtNanos: atNanos,
		Semantic: &trace.Semantic{Kind: "tick", Data: []byte(`{}`)},
	}
}

func FuzzApplyHostMIDI(f *testing.F) {
	f.Add([]byte{0x90, 0x10, 0x7f})
	f.Add([]byte{0xf0, 0x00, 0x00, 0x66, 0x14, 0x13, 0x00, 0xf7})
	f.Fuzz(func(t *testing.T, data []byte) {
		model := NewModel("V1.25")
		_, _ = model.ApplyHostMIDI(data)
		if _, err := json.Marshal(model.Snapshot()); err != nil {
			t.Fatal(err)
		}
	})
}
