package take5

import (
	"bytes"
	"testing"

	"github.com/misofm/dave/protocol"
)

func FuzzDecodeDumpMessage(f *testing.F) {
	f.Add(EditBufferDumpRequest())
	f.Add([]byte{0xf0, 0x01, 0x35, 0x04, 0xf7})
	f.Fuzz(func(t *testing.T, message []byte) {
		_, _ = DecodeDumpMessage(message)
	})
}

// Golden vectors in this file are transcriptions of Sequential Take 5 MIDI
// Implementation V2: p. 14 (identity), p. 15 (requests), pp. 16-17 (dumps
// and packing), pp. 4-6 (CC), and pp. 8-13 (NRPN).
func TestRequestGoldenVectors(t *testing.T) {
	t.Parallel()

	program, err := ProgramDumpRequest(ProgramAddress{Bank: 7, Program: 127})
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte{0xf0, 0x01, 0x35, 0x05, 0x07, 0x7f, 0xf7}; !bytes.Equal(program, want) {
		t.Fatalf("program request = % X, want % X", program, want)
	}
	edit := EditBufferDumpRequest()
	if want := []byte{0xf0, 0x01, 0x35, 0x06, 0xf7}; !bytes.Equal(edit, want) {
		t.Fatalf("edit-buffer request = % X, want % X", edit, want)
	}
	decoded, err := DecodeDumpMessage(program)
	if err != nil || decoded.Kind != RequestProgramDump || decoded.Request != (ProgramAddress{Bank: 7, Program: 127}) {
		t.Fatalf("DecodeDumpMessage(program) = %#v, %v", decoded, err)
	}
	decoded, err = DecodeDumpMessage(edit)
	if err != nil || decoded.Kind != RequestEditBufferDump {
		t.Fatalf("DecodeDumpMessage(edit) = %#v, %v", decoded, err)
	}
}

func TestDumpGoldenOuterFrames(t *testing.T) {
	t.Parallel()

	packed := testPacked()
	program, err := EncodeProgramDataDump(ProgramDumpAddress{Bank: 15, Program: 16}, packed)
	if err != nil {
		t.Fatal(err)
	}
	if len(program) != ProgramDumpSize || !bytes.Equal(program[:6], []byte{0xf0, 0x01, 0x35, 0x02, 0x0f, 0x10}) || program[len(program)-1] != 0xf7 {
		t.Fatalf("program dump outer frame invalid: len=%d prefix=% X", len(program), program[:6])
	}
	decoded, err := DecodeDumpMessage(program)
	if err != nil || decoded.Kind != ProgramDataDump || decoded.Program != (ProgramDumpAddress{Bank: 15, Program: 16}) || !bytes.Equal(decoded.Packed, packed) {
		t.Fatalf("DecodeDumpMessage(program) = %#v, %v", decoded, err)
	}

	edit, err := EncodeEditBufferDataDump(packed)
	if err != nil {
		t.Fatal(err)
	}
	if len(edit) != EditBufferDumpSize || !bytes.Equal(edit[:4], []byte{0xf0, 0x01, 0x35, 0x03}) || edit[len(edit)-1] != 0xf7 {
		t.Fatalf("edit dump outer frame invalid: len=%d prefix=% X", len(edit), edit[:4])
	}
	decoded, err = DecodeDumpMessage(edit)
	if err != nil || decoded.Kind != EditBufferDataDump || !bytes.Equal(decoded.Packed, packed) {
		t.Fatalf("DecodeDumpMessage(edit) = %#v, %v", decoded, err)
	}
}

func TestDumpCodecRejectsMalformedFrames(t *testing.T) {
	t.Parallel()

	valid, err := EncodeEditBufferDataDump(testPacked())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		edit func([]byte) []byte
	}{
		{"start", func(v []byte) []byte { v[0] = 0; return v }},
		{"model", func(v []byte) []byte { v[2] = 0x34; return v }},
		{"command", func(v []byte) []byte { v[3] = 0x04; return v }},
		{"size", func(v []byte) []byte { return v[:len(v)-1] }},
		{"packed byte", func(v []byte) []byte { v[4] = 0x80; return v }},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := DecodeDumpMessage(tt.edit(append([]byte(nil), valid...))); err == nil {
				t.Fatal("DecodeDumpMessage() error = nil")
			}
		})
	}
	if _, err := ProgramDumpRequest(ProgramAddress{Bank: 8}); err == nil {
		t.Error("ProgramDumpRequest() accepted out-of-range bank")
	}
	if _, err := ProgramDumpRequest(ProgramAddress{Program: 128}); err == nil {
		t.Error("ProgramDumpRequest() accepted non-7-bit program")
	}
	if _, err := EncodeProgramDataDump(ProgramDumpAddress{Bank: 16, Program: 1}, testPacked()); err == nil {
		t.Error("EncodeProgramDataDump() accepted out-of-range bank")
	}
	if _, err := EncodeProgramDataDump(ProgramDumpAddress{Bank: 0, Program: 0}, testPacked()); err == nil {
		t.Error("EncodeProgramDataDump() accepted out-of-range program")
	}
	oversized := make([]byte, ProgramDumpSize+1)
	oversized[0], oversized[len(oversized)-1] = 0xf0, 0xf7
	if _, err := DecodeDumpMessage(oversized); err == nil {
		t.Error("DecodeDumpMessage() accepted oversized input")
	}
}

func TestMSBitPackingPage17Vector(t *testing.T) {
	t.Parallel()

	input := []byte{0x80, 0x01, 0x82, 0x03, 0x04, 0x85, 0x06}
	// Page 17: the first output byte holds A7..G7, least-significant first.
	want := []byte{0x25, 0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	if got := PackMSBitPackets(input); !bytes.Equal(got, want) {
		t.Fatalf("PackMSBitPackets() = % X, want % X", got, want)
	}
	got, err := UnpackMSBitPackets(want)
	if err != nil || !bytes.Equal(got, input) {
		t.Fatalf("UnpackMSBitPackets() = % X, %v; want % X", got, err, input)
	}
	if _, err := UnpackMSBitPackets([]byte{0, 1}); err == nil {
		t.Fatal("UnpackMSBitPackets() accepted a short packet")
	}
}

func TestIdentityGoldenVector(t *testing.T) {
	t.Parallel()

	request, err := InquiryRequest(0x7f)
	if err != nil || !bytes.Equal(request, []byte{0xf0, 0x7e, 0x7f, 0x06, 0x01, 0xf7}) {
		t.Fatalf("InquiryRequest() = % X, %v", request, err)
	}
	if deviceID, err := DecodeInquiryRequest(request); err != nil || deviceID != 0x7f {
		t.Fatalf("DecodeInquiryRequest() = %d, %v", deviceID, err)
	}
	if _, err := DecodeInquiryRequest([]byte{0xf0, 0x7e, 0x7f, 0x06, 0x02, 0xf7}); err == nil {
		t.Fatal("DecodeInquiryRequest() accepted a reply command")
	}
	reply, err := EncodeIdentityReply(IdentityReply{DeviceID: 2, OSHigh: 1, OSMiddle: 2, OSLow: 3})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0xf0, 0x7e, 0x02, 0x06, 0x02, 0x01, 0x35, 0x01, 0x00, 0x00, 0x01, 0x02, 0x03, 0xf7}
	if !bytes.Equal(reply, want) {
		t.Fatalf("identity reply = % X, want % X", reply, want)
	}
	decoded, err := DecodeIdentityReply(reply)
	if err != nil || decoded != (IdentityReply{DeviceID: 2, OSHigh: 1, OSMiddle: 2, OSLow: 3}) {
		t.Fatalf("DecodeIdentityReply() = %#v, %v", decoded, err)
	}
	reply[6] = 0x36
	if _, err := DecodeIdentityReply(reply); err == nil {
		t.Fatal("DecodeIdentityReply() accepted wrong model")
	}
}

func TestControlChangeAndNRPNGoldenVectors(t *testing.T) {
	t.Parallel()

	cc, err := EncodeControlChange(ControlChange{Channel: 16, Controller: 85, Value: 12})
	if err != nil || !bytes.Equal(cc, []byte{0xbf, 0x55, 0x0c}) { // CC 85: range 0-12, p. 6.
		t.Fatalf("EncodeControlChange() = % X, %v", cc, err)
	}
	if _, err := EncodeControlChange(ControlChange{Channel: 1, Controller: 85, Value: 13}); err == nil {
		t.Fatal("EncodeControlChange() accepted value outside p. 6 range")
	}

	parameter := NRPN{Channel: 1, Number: 4097, Value: 100} // Global Master Fine Tune, p. 13.
	nrpn, err := EncodeNRPN(parameter)
	if err != nil {
		t.Fatal(err)
	}
	want := [4]protocol.Message{{0xb0, 99, 0x20}, {0xb0, 98, 0x01}, {0xb0, 6, 0x00}, {0xb0, 38, 0x64}}
	if nrpn != want {
		t.Fatalf("EncodeNRPN() = % X, want % X", nrpn, want)
	}
	decoded, err := DecodeNRPN(nrpn)
	if err != nil || decoded != parameter {
		t.Fatalf("DecodeNRPN() = %#v, %v", decoded, err)
	}
	for _, invalid := range []NRPN{{Channel: 0, Number: 1, Value: 0}, {Channel: 17, Number: 1, Value: 0}, {Channel: 1, Number: 9, Value: 0}, {Channel: 1, Number: 30, Value: 0}, {Channel: 1, Number: 4097, Value: 101}, {Channel: 1, Number: 4120, Value: 7}, {Channel: 1, Number: 4114, Value: 5}} {
		if _, err := EncodeNRPN(invalid); err == nil {
			t.Errorf("EncodeNRPN(%#v) error = nil", invalid)
		}
	}
}

func testPacked() []byte {
	packed := make([]byte, PackedDataSize)
	for i := range packed {
		packed[i] = byte(i % 0x80)
	}
	return packed
}
