package take5

import (
	"bytes"
	"strings"
	"testing"

	codec "github.com/misofm/dave/device/take5"
	"github.com/misofm/dave/trace"
)

func TestTwinRespondsToEditBufferRequest(t *testing.T) {
	t.Parallel()
	initial := packed(1)
	twin, err := New(initial)
	if err != nil {
		t.Fatal(err)
	}
	responses, err := twin.Apply(codec.EditBufferDumpRequest())
	if err != nil || len(responses) != 1 {
		t.Fatalf("Apply() = %#v, %v", responses, err)
	}
	message, err := codec.DecodeDumpMessage(responses[0])
	if err != nil || message.Kind != codec.EditBufferDataDump || !bytes.Equal(message.Packed, initial) {
		t.Fatalf("response = %#v, %v", message, err)
	}
}

func TestTwinRejectsWritesAndCopies(t *testing.T) {
	t.Parallel()
	initial := packed(1)
	twin, err := New(initial)
	if err != nil {
		t.Fatal(err)
	}
	initial[0] = 77
	got, _ := twin.EditBufferPacked()
	if got[0] != 1 {
		t.Fatalf("New aliased input: %d", got[0])
	}
	got[0] = 22
	again, _ := twin.EditBufferPacked()
	if again[0] != 1 {
		t.Fatalf("EditBufferPacked aliased output: %d", again[0])
	}

	write, _ := codec.EncodeEditBufferDataDump(packed(2))
	if _, err := twin.Apply(write); err == nil || !strings.Contains(err.Error(), "only edit-buffer requests") {
		t.Fatalf("Apply(edit dump) error = %v", err)
	}
}

func TestTwinReplaysOnlyAuthoritativeEditBufferDump(t *testing.T) {
	t.Parallel()
	twin, err := New(packed(1))
	if err != nil {
		t.Fatal(err)
	}
	updated := packed(7)
	frame, _ := codec.EncodeEditBufferDataDump(updated)
	records := []trace.Record{
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 1, AtNanos: 0, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.HostToDevice, Data: frame}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, AtNanos: 1, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: frame}},
	}
	if err := twin.ReplayAuthoritative(records); err != nil {
		t.Fatal(err)
	}
	got, _ := twin.EditBufferPacked()
	if !bytes.Equal(got, updated) {
		t.Fatalf("replayed buffer = % X, want % X", got[:8], updated[:8])
	}

	program, _ := codec.EncodeProgramDataDump(codec.ProgramDumpAddress{Bank: 0, Program: 1}, packed(3))
	rollbackFrame, _ := codec.EncodeEditBufferDataDump(packed(9))
	rollbackRecords := []trace.Record{
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 1, AtNanos: 0, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: rollbackFrame}},
		{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 2, AtNanos: 1, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.DeviceToHost, Data: program}},
	}
	beforeFailure, _ := twin.EditBufferPacked()
	if err := twin.ReplayAuthoritative(rollbackRecords); err == nil || !strings.Contains(err.Error(), "edit-buffer dump") {
		t.Fatalf("device-to-host program frame error = %v, want edit-buffer restriction", err)
	}
	afterFailure, _ := twin.EditBufferPacked()
	if !bytes.Equal(beforeFailure, afterFailure) {
		t.Fatal("failed replay partially mutated Take 5 twin")
	}
	if err := twin.ReplayAuthoritative([]trace.Record{{Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: 1, AtNanos: 0, Raw: &trace.RawFrame{Transport: "usb-midi", Direction: trace.HostToDevice, Data: []byte{0xf0, 0x01, 0x35, 0x04, 0xf7}}}}); err != nil {
		t.Fatalf("unrelated host frame should be ignored, got %v", err)
	}
}

func packed(seed byte) []byte {
	result := make([]byte, codec.PackedDataSize)
	for i := range result {
		result[i] = byte((int(seed) + i) & 0x7f)
	}
	return result
}
