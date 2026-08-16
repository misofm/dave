package midi1stream

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

func TestParserGoldenPacketBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		packets [][]byte
		want    [][]byte
	}{
		{
			name:    "fragmented sysex",
			packets: [][]byte{{0xf0, 0x01}, {0x02, 0xf7}},
			want:    [][]byte{{0xf0, 0x01, 0x02, 0xf7}},
		},
		{
			name:    "running status across packet",
			packets: [][]byte{{0x90, 60, 100, 61}, {110, 62, 120}},
			want:    [][]byte{{0x90, 60, 100}, {0x90, 61, 110}, {0x90, 62, 120}},
		},
		{
			name:    "realtime interleaved with sysex",
			packets: [][]byte{{0xf0, 0x01, 0xf8, 0x02}, {0xfa, 0xf7}},
			want:    [][]byte{{0xf8}, {0xfa}, {0xf0, 0x01, 0x02, 0xf7}},
		},
		{
			name:    "system common clears running status",
			packets: [][]byte{{0x90, 60, 100, 0xf1, 7, 61, 110}},
			want:    [][]byte{{0x90, 60, 100}, {0xf1, 7}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parser, err := New(Config{})
			if err != nil {
				t.Fatal(err)
			}
			var got [][]byte
			for _, packet := range test.packets {
				messages, err := parser.Push(packet)
				if err != nil {
					t.Fatalf("Push(% X) error = %v", packet, err)
				}
				got = append(got, messages...)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("messages = % X, want % X", got, test.want)
			}
		})
	}
}

func TestParserRejectsBoundViolationsAndRecovers(t *testing.T) {
	parser, err := New(Config{MaxMessageBytes: 4, MaxMessagesPerPush: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Push([]byte{0xf0, 1, 2, 3, 4}); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("oversize SysEx error = %v", err)
	}
	messages, err := parser.Push([]byte{0x90, 60, 100})
	if err != nil || !reflect.DeepEqual(messages, [][]byte{{0x90, 60, 100}}) {
		t.Fatalf("parser did not recover: messages=% X err=%v", messages, err)
	}
	if _, err := parser.Push([]byte{0xf8, 0xfa, 0xfc}); !errors.Is(err, ErrOutputLimit) {
		t.Fatalf("output bound error = %v", err)
	}
}

func TestParserCountsEOXAgainstSysExMaximum(t *testing.T) {
	parser, err := New(Config{MaxMessageBytes: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Push([]byte{0xf0, 1, 2, 3, 0xf7}); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("EOX-overflow SysEx error = %v", err)
	}
	messages, err := parser.Push([]byte{0xf0, 1, 2, 0xf7})
	if err != nil || !reflect.DeepEqual(messages, [][]byte{{0xf0, 1, 2, 0xf7}}) {
		t.Fatalf("parser did not recover after EOX-overflow: % X %v", messages, err)
	}
}

func TestParserClearsCompleteShortMessageWhenOutputIsFull(t *testing.T) {
	parser, err := New(Config{MaxMessagesPerPush: 1})
	if err != nil {
		t.Fatal(err)
	}
	messages, err := parser.Push([]byte{0x90, 60, 100, 61, 110})
	if !errors.Is(err, ErrOutputLimit) || !reflect.DeepEqual(messages, [][]byte{{0x90, 60, 100}}) {
		t.Fatalf("bounded Push() = % X, %v", messages, err)
	}
	messages, err = parser.Push([]byte{62, 120})
	if err != nil || !reflect.DeepEqual(messages, [][]byte{{0x90, 62, 120}}) {
		t.Fatalf("stale complete state leaked into next Push: % X, %v", messages, err)
	}
}

func TestParserDropsMalformedPartialSysExWithoutInventingMessage(t *testing.T) {
	parser, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	messages, err := parser.Push([]byte{0xf0, 1, 0x90, 60, 100})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(messages, [][]byte{{0x90, 60, 100}}) {
		t.Fatalf("messages = % X", messages)
	}
}

func TestParserCopiesOutput(t *testing.T) {
	parser, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	packet := []byte{0x90, 60, 100}
	messages, err := parser.Push(packet)
	if err != nil {
		t.Fatal(err)
	}
	packet[1] = 1
	messages[0][2] = 1
	if !bytes.Equal(messages[0], []byte{0x90, 60, 1}) {
		t.Fatalf("test mutation failed: % X", messages[0])
	}
	messages, err = parser.Push([]byte{61, 110})
	if err != nil || !bytes.Equal(messages[0], []byte{0x90, 61, 110}) {
		t.Fatalf("parser state aliased output: % X %v", messages, err)
	}
}

func TestResetDiscardsPartialMessageAtQueryBoundary(t *testing.T) {
	parser, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if messages, err := parser.Push([]byte{0xf0, 0x01, 0x02}); err != nil || len(messages) != 0 {
		t.Fatalf("partial Push = %v, %v", messages, err)
	}
	if err := parser.Reset(); err != nil {
		t.Fatal(err)
	}
	messages, err := parser.Push([]byte{0x03, 0xf7})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || len(messages[0]) != 1 || messages[0][0] != 0xf7 {
		t.Fatalf("post-reset continuation = %v, want only standalone EOX", messages)
	}
}

func FuzzParserPush(f *testing.F) {
	f.Add([]byte{0xf0, 1, 2, 0xf7})
	f.Add([]byte{0x90, 60, 100, 61, 110})
	f.Add([]byte{0xf8, 0xf0, 0xf8, 0xf7})
	f.Fuzz(func(t *testing.T, packet []byte) {
		parser, err := New(Config{})
		if err != nil {
			t.Fatal(err)
		}
		messages, _ := parser.Push(packet)
		for _, message := range messages {
			if len(message) == 0 || len(message) > MaxMessageBytes {
				t.Fatalf("invalid emitted message length %d", len(message))
			}
			if message[0] == 0xf0 && message[len(message)-1] != 0xf7 {
				t.Fatalf("incomplete SysEx emitted: % X", message)
			}
		}
	})
}
