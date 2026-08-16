package circuittracks

import (
	"bytes"
	"testing"
)

func FuzzDecodePatchMessage(f *testing.F) {
	request, _ := CurrentPatchRequest(Synth1)
	patch := make([]byte, PatchSize)
	replacement, _ := EncodeReplaceCurrentPatch(Synth2, patch)
	f.Add(request)
	f.Add(replacement)
	f.Fuzz(func(t *testing.T, message []byte) {
		_, _ = DecodePatchMessage(message)
	})
}

func TestCurrentPatchRequestGoldenVectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		part SynthPart
		want []byte
	}{
		{
			name: "synth 1",
			part: Synth1,
			want: []byte{0xf0, 0x00, 0x20, 0x29, 0x01, 0x64, 0x40, 0x00, 0xf7},
		},
		{
			name: "synth 2",
			part: Synth2,
			want: []byte{0xf0, 0x00, 0x20, 0x29, 0x01, 0x64, 0x40, 0x01, 0xf7},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := CurrentPatchRequest(tt.part)
			if err != nil {
				t.Fatalf("CurrentPatchRequest() error = %v", err)
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("CurrentPatchRequest() = % X, want % X", got, tt.want)
			}
			decoded, err := DecodePatchMessage(got)
			if err != nil {
				t.Fatalf("DecodePatchMessage() error = %v", err)
			}
			if decoded.Kind != CurrentPatchDumpRequest || decoded.Part != tt.part {
				t.Errorf("decoded = %#v, want current-patch request for part %d", decoded, tt.part)
			}
		})
	}
}

func TestReplaceCurrentPatchGoldenVector(t *testing.T) {
	t.Parallel()

	patch := testPatch()
	got, err := EncodeReplaceCurrentPatch(Synth2, patch)
	if err != nil {
		t.Fatalf("EncodeReplaceCurrentPatch() error = %v", err)
	}
	if len(got) != 350 {
		t.Fatalf("encoded message length = %d, want 350", len(got))
	}
	wantPrefix := []byte{0xf0, 0x00, 0x20, 0x29, 0x01, 0x64, 0x00, 0x01, 0x00, 0x00, 0x01, 0x02}
	if !bytes.Equal(got[:len(wantPrefix)], wantPrefix) {
		t.Errorf("encoded prefix = % X, want % X", got[:len(wantPrefix)], wantPrefix)
	}
	if got[len(got)-1] != 0xf7 {
		t.Errorf("encoded terminator = 0x%02X, want F7", got[len(got)-1])
	}

	decoded, err := DecodePatchMessage(got)
	if err != nil {
		t.Fatalf("DecodePatchMessage() error = %v", err)
	}
	if decoded.Kind != ReplaceCurrentPatch || decoded.Part != Synth2 || !bytes.Equal(decoded.Patch, patch) {
		t.Errorf("decoded = %#v, want replace-current Synth2 and original patch", decoded)
	}
}

func TestReplaceStoredPatchGoldenVector(t *testing.T) {
	t.Parallel()

	patch := testPatch()
	got, err := EncodeReplaceStoredPatch(63, patch)
	if err != nil {
		t.Fatalf("EncodeReplaceStoredPatch() error = %v", err)
	}
	if len(got) != 350 {
		t.Fatalf("encoded message length = %d, want 350", len(got))
	}
	wantPrefix := []byte{0xf0, 0x00, 0x20, 0x29, 0x01, 0x64, 0x01, 0x3f, 0x00, 0x00, 0x01, 0x02}
	if !bytes.Equal(got[:len(wantPrefix)], wantPrefix) {
		t.Errorf("encoded prefix = % X, want % X", got[:len(wantPrefix)], wantPrefix)
	}
	if got[len(got)-1] != 0xf7 {
		t.Errorf("encoded terminator = 0x%02X, want F7", got[len(got)-1])
	}

	decoded, err := DecodePatchMessage(got)
	if err != nil {
		t.Fatalf("DecodePatchMessage() error = %v", err)
	}
	if decoded.Kind != ReplaceStoredPatch || decoded.Slot != 63 || !bytes.Equal(decoded.Patch, patch) {
		t.Errorf("decoded = %#v, want replace-stored slot 63 and original patch", decoded)
	}
}

func TestEncodersRejectInvalidInput(t *testing.T) {
	t.Parallel()

	patch := testPatch()
	patch[17] = 0x80

	if _, err := CurrentPatchRequest(SynthPart(2)); err == nil {
		t.Error("CurrentPatchRequest() error = nil, want invalid-part error")
	}
	if _, err := EncodeReplaceCurrentPatch(SynthPart(2), testPatch()); err == nil {
		t.Error("EncodeReplaceCurrentPatch() error = nil, want invalid-part error")
	}
	if _, err := EncodeReplaceCurrentPatch(Synth1, testPatch()[:PatchSize-1]); err == nil {
		t.Error("EncodeReplaceCurrentPatch() error = nil, want bad-size error")
	}
	if _, err := EncodeReplaceCurrentPatch(Synth1, patch); err == nil {
		t.Error("EncodeReplaceCurrentPatch() error = nil, want non-7-bit error")
	}
	if _, err := EncodeReplaceStoredPatch(-1, testPatch()); err == nil {
		t.Error("EncodeReplaceStoredPatch() error = nil, want slot error")
	}
	if _, err := EncodeReplaceStoredPatch(64, testPatch()); err == nil {
		t.Error("EncodeReplaceStoredPatch() error = nil, want slot error")
	}
}

func TestDecodePatchMessageRejectsMalformedFrames(t *testing.T) {
	t.Parallel()

	valid, err := EncodeReplaceCurrentPatch(Synth1, testPatch())
	if err != nil {
		t.Fatalf("EncodeReplaceCurrentPatch() error = %v", err)
	}

	tests := []struct {
		name string
		edit func([]byte) []byte
	}{
		{name: "missing start", edit: func(frame []byte) []byte { frame[0] = 0; return frame }},
		{name: "wrong header", edit: func(frame []byte) []byte { frame[5] = 0x65; return frame }},
		{name: "non-7-bit payload", edit: func(frame []byte) []byte { frame[9] = 0x80; return frame }},
		{name: "bad reserved", edit: func(frame []byte) []byte { frame[8] = 1; return frame }},
		{name: "wrong length", edit: func(frame []byte) []byte { return frame[:len(frame)-1] }},
		{name: "unsupported command", edit: func(frame []byte) []byte { frame[6] = 2; return frame }},
		{name: "oversized", edit: func(frame []byte) []byte { return append(frame[:len(frame)-1], 0, 0xf7) }},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			frame := append([]byte(nil), valid...)
			if _, err := DecodePatchMessage(tt.edit(frame)); err == nil {
				t.Fatal("DecodePatchMessage() error = nil, want validation error")
			}
		})
	}
}

func testPatch() []byte {
	patch := make([]byte, PatchSize)
	for i := range patch {
		patch[i] = byte(i % 0x80)
	}
	return patch
}
