package yamaham

import (
	"bytes"
	"testing"
)

func TestIdentityGoldenVectors(t *testing.T) {
	if got, want := IdentityRequest(), []byte{0xf0, 0x7e, 0x7f, 0x06, 0x01, 0xf7}; !bytes.Equal(got, want) {
		t.Fatalf("identity request = % X, want % X", got, want)
	}
	models := []struct {
		model Model
		high  byte
	}{
		{MontageM6, 0x65}, {MontageM7, 0x66}, {MontageM8X, 0x67},
		{MODXM6, 0x6e}, {MODXM7, 0x6f}, {MODXM8, 0x70},
	}
	for _, test := range models {
		t.Run(test.model.String(), func(t *testing.T) {
			encoded, err := EncodeIdentityReply(IdentityReply{Model: test.model, VersionOffsetTenths: 21})
			if err != nil {
				t.Fatal(err)
			}
			want := []byte{0xf0, 0x7e, 0x7f, 0x06, 0x02, 0x43, 0x00, 0x41, test.high, 0x06, 21, 0x00, 0x00, 0x7f, 0xf7}
			if !bytes.Equal(encoded, want) {
				t.Fatalf("identity reply = % X, want % X", encoded, want)
			}
			decoded, err := DecodeIdentityReply(encoded)
			if err != nil || decoded != (IdentityReply{Model: test.model, VersionOffsetTenths: 21}) {
				t.Fatalf("decoded = %+v, err = %v", decoded, err)
			}
		})
	}
}

func TestPerformanceNameGoldenVectors(t *testing.T) {
	request, err := PerformanceNameRequest(0)
	if err != nil {
		t.Fatal(err)
	}
	wantRequest := []byte{0xf0, 0x43, 0x30, 0x7f, 0x1c, 0x0d, 0x06, 0x00, 0x00, 0x00, 0xf7}
	if !bytes.Equal(request, wantRequest) {
		t.Fatalf("request = % X, want % X", request, wantRequest)
	}
	name := []byte("Dave Performance    ")
	response, err := encodePerformanceNameObservation(0, name)
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := []byte{0xf0, 0x43, 0x10, 0x7f, 0x1c, 0x0d, 0x06, 0x00, 0x00, 0x00}
	if !bytes.Equal(response[:len(wantPrefix)], wantPrefix) || response[len(response)-1] != 0xf7 {
		t.Fatalf("response envelope = % X", response)
	}
	decoded, err := DecodePerformanceNameObservation(response, 0)
	if err != nil || !bytes.Equal(decoded[:], name) {
		t.Fatalf("decoded = %q, err = %v", decoded, err)
	}
}

func TestPerformanceBulkHeaderRequestIsNotParameterRequest(t *testing.T) {
	got, err := PerformanceEditBufferDumpRequest(15)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0xf0, 0x43, 0x2f, 0x7f, 0x1c, 0x0d, 0x04, 0x04, 0x00, 0x00, 0xf7}
	if !bytes.Equal(got, want) {
		t.Fatalf("bulk request = % X, want % X", got, want)
	}
	deviceNumber, err := DecodePerformanceEditBufferDumpRequest(got)
	if err != nil || deviceNumber != 15 {
		t.Fatalf("decoded bulk request = %d, %v", deviceNumber, err)
	}
	if _, err := DecodeParameterRequest(got); err == nil {
		t.Fatal("bulk request decoded as parameter request")
	}
}

func TestPerformanceBulkRecordGoldenAndMaximumVectors(t *testing.T) {
	header := []byte{0xf0, 0x43, 0x00, 0x7f, 0x1c, 0x00, 0x05, 0x0d, 0x04, 0x04, 0x00, 0x00, 0x6b, 0xf7}
	record, err := DecodePerformanceBulkRecord(header)
	if err != nil {
		t.Fatal(err)
	}
	if record.Kind != PerformanceBulkHeader || record.Address != CurrentPerformanceBulkHeaderAddress() || len(record.Data) != 0 {
		t.Fatalf("header = %#v", record)
	}

	data := make([]byte, MaxPerformanceBulkDataBytes)
	maximum := performanceBulkRecordForTest(0, Address{0x06, 0x00, 0x10, 0x00}, data)
	if len(maximum) != MaxPerformanceBulkRecordBytes || maximum[5] != 0x17 || maximum[6] != 0x41 {
		t.Fatalf("maximum frame len/count = %d, %02X %02X", len(maximum), maximum[5], maximum[6])
	}
	record, err = DecodePerformanceBulkRecord(maximum)
	if err != nil || len(record.Data) != MaxPerformanceBulkDataBytes || record.Kind != PerformanceBulkData {
		t.Fatalf("maximum record = len %d, kind %q, err %v", len(record.Data), record.Kind, err)
	}
	record.Data[0] = 1
	again, err := DecodePerformanceBulkRecord(maximum)
	if err != nil || again.Data[0] != 0 {
		t.Fatal("decoded bulk data aliases input or another result")
	}
}

func TestPerformanceBulkRecordPublishedAddressFamilies(t *testing.T) {
	tests := []struct {
		address Address
		size    int
	}{
		{Address{0x00, 0x00, 0x7f, 0x00}, 6},
		{Address{0x06, 0x00, 0x00, 0x00}, 20},
		{Address{0x06, 0x05, 0x1f, 0x00}, 16},
		{Address{0x06, 0x08, 0x37, 0x00}, 102},
		{Address{0x1f, 0x03, 0x07, 0x00}, 80},
		{Address{0x1f, 0x08, 0x37, 0x00}, 102},
		{Address{0x2f, 0x04, 0x7f, 0x00}, 106},
		{Address{0x2f, 0x10, 72, 0x00}, 64},
		{Address{0x3f, 0x02, 0x07, 0x00}, 76},
		{Address{0x4f, 0x05, 0x00, 0x00}, 34},
		{CurrentPerformanceBulkFooterAddress(), 0},
	}
	for _, test := range tests {
		data := make([]byte, test.size)
		if test.address == CurrentPerformanceNameAddress() {
			copy(data, []byte("Dave Performance    "))
		}
		message := performanceBulkRecordForTest(0, test.address, data)
		if _, err := DecodePerformanceBulkRecord(message); err != nil {
			t.Fatalf("address % X size %d: %v", test.address, test.size, err)
		}
	}
}

func TestPerformanceBulkRecordFailsClosed(t *testing.T) {
	valid := performanceBulkRecordForTest(0, CurrentPerformanceBulkHeaderAddress(), nil)
	tests := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"short", func([]byte) []byte { return []byte{0xf0, 0x43, 0x00} }},
		{"wrong end", func(message []byte) []byte { message[len(message)-1] = 0; return message }},
		{"non-7-bit", func(message []byte) []byte { message[8] = 0x80; return message }},
		{"count below five", func(message []byte) []byte { message[6] = 4; return message }},
		{"count mismatch", func(message []byte) []byte { message[6] = 6; return message }},
		{"bad checksum", func(message []byte) []byte { message[len(message)-2] ^= 1; return message }},
		{"nonzero device", func(message []byte) []byte { message[2] = 1; return message }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			message := test.mutate(append([]byte(nil), valid...))
			if _, err := DecodePerformanceBulkRecord(message); err == nil {
				t.Fatal("invalid bulk record was accepted")
			}
		})
	}
	for _, test := range []struct {
		address Address
		size    int
	}{
		{Address{0x06, 0x00, 0x13, 0x00}, 1},
		{Address{0x06, 0x05, 0x20, 0x00}, 16},
		{Address{0x04, 0x04, 0x01, 0x00}, 0},
		{Address{0x06, 0x00, 0x00, 0x00}, 19},
	} {
		if _, err := DecodePerformanceBulkRecord(performanceBulkRecordForTest(0, test.address, make([]byte, test.size))); err == nil {
			t.Fatalf("undocumented address/size % X/%d was accepted", test.address, test.size)
		}
	}
}

func TestPerformanceBulkTransactionAcceptsUnorderedStrictSubset(t *testing.T) {
	transaction := NewPerformanceBulkTransaction()
	ambient := []byte{0xfe}
	if accepted, complete, err := transaction.Consume(ambient); err != nil || accepted || complete {
		t.Fatalf("ambient frame = %t, %t, %v", accepted, complete, err)
	}
	header := performanceBulkRecordForTest(0, CurrentPerformanceBulkHeaderAddress(), nil)
	part := performanceBulkRecordForTest(0, Address{0x1f, 0x00, 0x08, 0x00}, make([]byte, 26))
	common := performanceBulkRecordForTest(0, Address{0x06, 0x00, 0x09, 0x00}, make([]byte, 68))
	footer := performanceBulkRecordForTest(0, CurrentPerformanceBulkFooterAddress(), nil)
	for index, message := range [][]byte{header, part, common, footer} {
		accepted, complete, err := transaction.Consume(message)
		if err != nil || !accepted || complete != (index == 3) {
			t.Fatalf("record %d = %t, %t, %v", index, accepted, complete, err)
		}
	}
	if !transaction.Complete() || transaction.RecordCount() != 4 || transaction.ByteCount() != len(header)+len(part)+len(common)+len(footer) {
		t.Fatalf("transaction state = complete:%t records:%d bytes:%d", transaction.Complete(), transaction.RecordCount(), transaction.ByteCount())
	}
	blocks := transaction.Blocks()
	if len(blocks) != 2 || len(blocks[Address{0x1f, 0x00, 0x08, 0x00}]) != 26 {
		t.Fatalf("blocks = %#v", blocks)
	}
	blocks[Address{0x1f, 0x00, 0x08, 0x00}][0] = 1
	if transaction.Blocks()[Address{0x1f, 0x00, 0x08, 0x00}][0] != 0 {
		t.Fatal("Blocks aliases transaction storage")
	}
}

func TestPerformanceBulkTransactionAllowsEmptyDocumentedSubset(t *testing.T) {
	transaction := NewPerformanceBulkTransaction()
	for _, message := range [][]byte{
		performanceBulkRecordForTest(0, CurrentPerformanceBulkHeaderAddress(), nil),
		performanceBulkRecordForTest(0, CurrentPerformanceBulkFooterAddress(), nil),
	} {
		if accepted, _, err := transaction.Consume(message); err != nil || !accepted {
			t.Fatalf("empty subset record = %t, %v", accepted, err)
		}
	}
	if !transaction.Complete() || len(transaction.Blocks()) != 0 {
		t.Fatalf("empty subset transaction = %#v", transaction)
	}
}

func TestPerformanceBulkTransactionRejectsInvalidStateWithoutMutation(t *testing.T) {
	header := performanceBulkRecordForTest(0, CurrentPerformanceBulkHeaderAddress(), nil)
	footer := performanceBulkRecordForTest(0, CurrentPerformanceBulkFooterAddress(), nil)
	data := performanceBulkRecordForTest(0, Address{0x06, 0x00, 0x09, 0x00}, make([]byte, 68))
	badChecksum := append([]byte(nil), data...)
	badChecksum[len(badChecksum)-2] ^= 1
	tests := []struct {
		name     string
		messages [][]byte
	}{
		{"data before header", [][]byte{data}},
		{"footer before header", [][]byte{footer}},
		{"nested header", [][]byte{header, header}},
		{"duplicate address", [][]byte{header, data, data}},
		{"malformed relevant", [][]byte{header, badChecksum}},
		{"after footer", [][]byte{header, footer, data}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			transaction := NewPerformanceBulkTransaction()
			for index, message := range test.messages {
				_, _, err := transaction.Consume(message)
				if index == len(test.messages)-1 {
					if err == nil {
						t.Fatal("invalid transaction was accepted")
					}
					return
				}
				if err != nil {
					t.Fatalf("setup record %d: %v", index, err)
				}
			}
		})
	}

	transaction := NewPerformanceBulkTransaction()
	transaction.records = MaxPerformanceBulkRecords
	if _, _, err := transaction.Consume(header); err == nil || transaction.RecordCount() != MaxPerformanceBulkRecords {
		t.Fatal("record bound did not fail without mutation")
	}
	transaction = NewPerformanceBulkTransaction()
	transaction.bytes = MaxPerformanceBulkBytes
	if _, _, err := transaction.Consume(header); err == nil || transaction.ByteCount() != MaxPerformanceBulkBytes {
		t.Fatal("byte bound did not fail without mutation")
	}
}

func performanceBulkRecordForTest(deviceNumber byte, address Address, data []byte) []byte {
	wireCount := len(data) + 5
	message := []byte{0xf0, 0x43, deviceNumber & 0x0f, 0x7f, 0x1c, byte(wireCount >> 7), byte(wireCount & 0x7f), 0x0d}
	message = append(message, address[:]...)
	message = append(message, data...)
	sum := int(ModelID)
	for _, value := range address {
		sum += int(value)
	}
	for _, value := range data {
		sum += int(value)
	}
	message = append(message, byte(-sum)&0x7f, 0xf7)
	return message
}

func TestYamahaMCodecFailsClosed(t *testing.T) {
	validName := []byte("Dave Performance    ")
	valid, err := encodePerformanceNameObservation(2, validName)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		fn   func() error
	}{
		{"device number", func() error { _, err := PerformanceNameRequest(16); return err }},
		{"short identity", func() error { _, err := DecodeIdentityReply([]byte{0xf0, 0xf7}); return err }},
		{"unknown identity model", func() error {
			bad := []byte{0xf0, 0x7e, 0x7f, 0x06, 0x02, 0x43, 0x00, 0x41, 0x64, 0x06, 0x00, 0x00, 0x00, 0x7f, 0xf7}
			_, err := DecodeIdentityReply(bad)
			return err
		}},
		{"short name", func() error { _, err := encodePerformanceNameObservation(0, validName[:19]); return err }},
		{"invalid name byte", func() error {
			bad := append([]byte(nil), validName...)
			bad[4] = 0x1f
			_, err := encodePerformanceNameObservation(0, bad)
			return err
		}},
		{"wrong response device", func() error { _, err := DecodePerformanceNameObservation(valid, 3); return err }},
		{"oversize change", func() error { _, err := DecodeParameterChange(make([]byte, 268)); return err }},
		{"non-7-bit change", func() error {
			bad := append([]byte(nil), valid...)
			bad[10] = 0x80
			_, err := DecodeParameterChange(bad)
			return err
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.fn(); err == nil {
				t.Fatal("expected error")
			}
		})
	}

	decoded, err := DecodeParameterChange(valid)
	if err != nil {
		t.Fatal(err)
	}
	decoded.Data[0] = 'X'
	again, err := DecodePerformanceNameObservation(valid, 2)
	if err != nil || again[0] != 'D' {
		t.Fatalf("decoded data aliases input: %q, %v", again, err)
	}
}

func TestValidatePerformanceName(t *testing.T) {
	valid := []byte("Dave Performance    ")
	if err := ValidatePerformanceName(valid); err != nil {
		t.Fatal(err)
	}
	for _, value := range [][]byte{
		valid[:19],
		append(append([]byte(nil), valid...), 'X'),
		append([]byte{0x1f}, valid[1:]...),
	} {
		if err := ValidatePerformanceName(value); err == nil {
			t.Fatalf("invalid Performance name % X was accepted", value)
		}
	}
}

func FuzzDecodeYamahaM(f *testing.F) {
	f.Add(IdentityRequest())
	name := []byte("Dave Performance    ")
	response, _ := encodePerformanceNameObservation(0, name)
	f.Add(response)
	f.Fuzz(func(t *testing.T, message []byte) {
		_, _ = DecodeIdentityReply(message)
		_, _ = DecodeParameterRequest(message)
		_, _ = DecodeParameterChange(message)
		_, _ = DecodePerformanceNameObservation(message, 0)
		_, _ = DecodePerformanceBulkRecord(message)
	})
}
