package wire

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/misofm/dave/profile"
	"github.com/misofm/dave/runtime"
)

func TestBuildYamahaMReadOnlyQueryGoldenVectors(t *testing.T) {
	for _, path := range []string{
		"../examples/devices/yamaha.montage-m.json",
		"../examples/devices/yamaha.modx-m.json",
	} {
		p, err := profile.LoadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(p.ID+"/identity", func(t *testing.T) {
			got, err := Build(p, runtime.Request{
				Device: p.ID, Operation: profile.Query, Target: "device.identity.request",
				Payload: json.RawMessage("{}"),
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []int{0xf0, 0x7e, 0x7f, 0x06, 0x01, 0xf7}
			if len(got.Frames) != 1 || !reflect.DeepEqual(got.Frames[0].Bytes, want) ||
				got.Frames[0].Protocol != "yamaha.m.sysex" || got.Frames[0].Phase != "execute" {
				t.Fatalf("frames = %#v, want one Yamaha identity frame %v", got.Frames, want)
			}
			if got.Semantic.Executable {
				t.Fatal("dry-run Yamaha query was marked executable")
			}
		})
		t.Run(p.ID+"/performance-name", func(t *testing.T) {
			got, err := Build(p, runtime.Request{
				Device: p.ID, Operation: profile.Query, Target: "synth.performance.name.request",
				Payload: json.RawMessage("{\"deviceNumber\":15}"),
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []int{0xf0, 0x43, 0x3f, 0x7f, 0x1c, 0x0d, 0x06, 0x00, 0x00, 0x00, 0xf7}
			if len(got.Frames) != 1 || !reflect.DeepEqual(got.Frames[0].Bytes, want) {
				t.Fatalf("frames = %#v, want %v", got.Frames, want)
			}
		})
		t.Run(p.ID+"/performance-bulk", func(t *testing.T) {
			got, err := Build(p, runtime.Request{
				Device: p.ID, Operation: profile.Query, Target: "synth.performance.bulk.request",
				Payload: json.RawMessage("{\"deviceNumber\":0}"),
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []int{0xf0, 0x43, 0x20, 0x7f, 0x1c, 0x0d, 0x04, 0x04, 0x00, 0x00, 0xf7}
			if len(got.Frames) != 1 || !reflect.DeepEqual(got.Frames[0].Bytes, want) {
				t.Fatalf("frames = %#v, want %v", got.Frames, want)
			}
		})
	}
}

func TestBuildYamahaMRejectsAmbiguousOrMutatingRequests(t *testing.T) {
	p, err := profile.LoadFile("../examples/devices/yamaha.montage-m.json")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		target    string
		operation profile.Operation
		payload   json.RawMessage
	}{
		{name: "missing device", target: "synth.performance.name.request", operation: profile.Query, payload: json.RawMessage("{}")},
		{name: "null device", target: "synth.performance.name.request", operation: profile.Query, payload: json.RawMessage("{\"deviceNumber\":null}")},
		{name: "negative device", target: "synth.performance.name.request", operation: profile.Query, payload: json.RawMessage("{\"deviceNumber\":-1}")},
		{name: "large device", target: "synth.performance.name.request", operation: profile.Query, payload: json.RawMessage("{\"deviceNumber\":16}")},
		{name: "duplicate device", target: "synth.performance.name.request", operation: profile.Query, payload: json.RawMessage("{\"deviceNumber\":0,\"deviceNumber\":1}")},
		{name: "unknown field", target: "synth.performance.name.request", operation: profile.Query, payload: json.RawMessage("{\"deviceNumber\":0,\"write\":true}")},
		{name: "null identity", target: "device.identity.request", operation: profile.Query, payload: json.RawMessage("null")},
		{name: "identity field", target: "device.identity.request", operation: profile.Query, payload: json.RawMessage("{\"deviceNumber\":0}")},
		{name: "mutation", target: "synth.performance.name.request", operation: profile.SetVolatile, payload: json.RawMessage("{\"deviceNumber\":0}")},
		{name: "bulk nonzero device", target: "synth.performance.bulk.request", operation: profile.Query, payload: json.RawMessage("{\"deviceNumber\":1}")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Build(p, runtime.Request{Device: p.ID, Operation: test.operation, Target: test.target, Payload: test.payload})
			if err == nil {
				t.Fatal("request unexpectedly compiled")
			}
			if test.operation == profile.Query {
				var wireErr *Error
				if !errors.As(err, &wireErr) || wireErr.Code != ErrInvalidPayload {
					t.Fatalf("error = %v, want %q", err, ErrInvalidPayload)
				}
			}
		})
	}
}

func TestYamahaMBindingIsProfileAndOperationBound(t *testing.T) {
	p, err := profile.LoadFile("../examples/devices/yamaha.montage-m.json")
	if err != nil {
		t.Fatal(err)
	}
	p.ID = "yamaha.unregistered"
	_, err = Build(p, runtime.Request{
		Device: p.ID, Operation: profile.Query, Target: "device.identity.request", Payload: json.RawMessage("{}"),
	})
	var wireErr *Error
	if !errors.As(err, &wireErr) || wireErr.Code != ErrUnsupportedBinding {
		t.Fatalf("unregistered profile error = %v", err)
	}
}
