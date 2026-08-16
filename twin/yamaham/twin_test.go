package yamaham

import (
	"bytes"
	"testing"

	codec "github.com/misofm/dave/device/yamaham"
	"github.com/misofm/dave/trace"
)

func TestTwinReadOnlyQueries(t *testing.T) {
	name := []byte("Dave Performance    ")
	twin, err := New(codec.MontageM8X, 21, 2, name)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := twin.Apply(codec.IdentityRequest())
	if err != nil || len(identity) != 1 {
		t.Fatalf("identity frames = %d, err = %v", len(identity), err)
	}
	reply, err := codec.DecodeIdentityReply(identity[0])
	if err != nil || reply.Model != codec.MontageM8X {
		t.Fatalf("identity = %+v, err = %v", reply, err)
	}
	request, _ := codec.PerformanceNameRequest(2)
	responses, err := twin.Apply(request)
	if err != nil || len(responses) != 1 {
		t.Fatalf("name frames = %d, err = %v", len(responses), err)
	}
	got, err := codec.DecodePerformanceNameObservation(responses[0], 2)
	if err != nil || !bytes.Equal(got[:], name) {
		t.Fatalf("name = %q, err = %v", got, err)
	}
	wrongDevice, _ := codec.PerformanceNameRequest(1)
	if _, err := twin.Apply(wrongDevice); err == nil {
		t.Fatal("wrong-device request accepted")
	}
	bulk, _ := codec.PerformanceEditBufferDumpRequest(2)
	if _, err := twin.Apply(bulk); err == nil {
		t.Fatal("nonzero-device bulk request accepted without a physical checksum fixture")
	}
}

func TestTwinEmitsAndReplaysPerformanceBulkAtomically(t *testing.T) {
	original := []byte("Original Performance")
	updated := []byte("Updated Performance ")
	source, err := New(codec.MODXM6, 10, 0, updated)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := codec.PerformanceEditBufferDumpRequest(0)
	responses, err := source.Apply(request)
	if err != nil || len(responses) != 3 {
		t.Fatalf("bulk responses = %d, %v", len(responses), err)
	}
	transaction := codec.NewPerformanceBulkTransaction()
	for index, response := range responses {
		accepted, complete, err := transaction.Consume(response)
		if err != nil || !accepted || complete != (index == len(responses)-1) {
			t.Fatalf("bulk response %d = %t, %t, %v", index, accepted, complete, err)
		}
	}
	if got := transaction.Blocks()[codec.CurrentPerformanceNameAddress()]; !bytes.Equal(got, updated) {
		t.Fatalf("bulk name = %q", got)
	}

	twin, err := New(codec.MODXM6, 10, 0, original)
	if err != nil {
		t.Fatal(err)
	}
	identity, _ := codec.EncodeIdentityReply(codec.IdentityReply{Model: codec.MODXM6, VersionOffsetTenths: 11})
	records := []trace.Record{rawRecordAt(1, trace.DeviceToHost, "coremidi", "endpoint-1", identity)}
	for index, response := range responses {
		records = append(records, rawRecordAt(uint64(index+2), trace.DeviceToHost, "coremidi", "endpoint-1", response))
	}
	if err := twin.ReplayAuthoritative(records); err != nil {
		t.Fatal(err)
	}
	name, _ := twin.PerformanceNameRaw()
	if !bytes.Equal(name, updated) {
		t.Fatalf("replayed bulk name = %q", name)
	}
	blocks, _ := twin.PerformanceBlocks()
	blocks[codec.CurrentPerformanceNameAddress()][0] = 'X'
	again, _ := twin.PerformanceNameRaw()
	if !bytes.Equal(again, updated) {
		t.Fatal("PerformanceBlocks aliases twin state")
	}

	if err := twin.ReplayAuthoritative(records[:len(records)-1]); err == nil {
		t.Fatal("incomplete bulk transaction was accepted")
	}
	afterIncomplete, _ := twin.PerformanceNameRaw()
	if !bytes.Equal(afterIncomplete, updated) {
		t.Fatal("incomplete bulk transaction mutated twin")
	}
	mixed := append([]trace.Record(nil), records...)
	mixed[2] = rawRecordAt(mixed[2].Sequence, trace.DeviceToHost, "coremidi", "endpoint-2", mixed[2].Raw.Data)
	if err := twin.ReplayAuthoritative(mixed); err == nil {
		t.Fatal("mixed-endpoint bulk transaction was accepted")
	}
	afterMixed, _ := twin.PerformanceNameRaw()
	if !bytes.Equal(afterMixed, updated) {
		t.Fatal("mixed-endpoint bulk transaction mutated twin")
	}

	deviceTwo, err := New(codec.MODXM6, 10, 2, original)
	if err != nil {
		t.Fatal(err)
	}
	if err := deviceTwo.ReplayAuthoritative(records); err == nil {
		t.Fatal("device-2 twin accepted device-0 Performance bulk data")
	}
	deviceTwoName, _ := deviceTwo.PerformanceNameRaw()
	if !bytes.Equal(deviceTwoName, original) {
		t.Fatal("wrong-device bulk transaction mutated twin")
	}
}

func TestNewRejectsMalformedPerformanceName(t *testing.T) {
	valid := []byte("Dave Performance    ")
	for _, value := range [][]byte{
		valid[:19],
		append(append([]byte(nil), valid...), 'X'),
		append([]byte{0x1f}, valid[1:]...),
	} {
		if _, err := New(codec.MontageM6, 10, 0, value); err == nil {
			t.Fatalf("invalid Performance name % X was accepted", value)
		}
	}
}

func TestTwinReplayIsAuthoritativeAndAtomic(t *testing.T) {
	original := []byte("Original Performance")
	twin, err := New(codec.MODXM6, 10, 0, original)
	if err != nil {
		t.Fatal(err)
	}
	updated := []byte("Updated Performance ")
	updatedTwin, err := New(codec.MODXM6, 10, 0, updated)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := codec.PerformanceNameRequest(0)
	responses, err := updatedTwin.Apply(request)
	if err != nil {
		t.Fatal(err)
	}
	observation := responses[0]
	matchingIdentity, _ := codec.EncodeIdentityReply(codec.IdentityReply{Model: codec.MODXM6, VersionOffsetTenths: 10})
	unrelatedParameter := []byte{0xf0, 0x43, 0x10, 0x7f, 0x1c, 0x0d, 0x07, 0x00, 0x00, 0x00, 0x00, 0xf7}
	records := []trace.Record{
		rawRecord(1, trace.HostToDevice, request),
		rawRecordWithTransport(2, trace.DeviceToHost, "coremidi", matchingIdentity),
		rawRecordWithTransport(3, trace.DeviceToHost, "coremidi", []byte{0xfe}),
		rawRecordWithTransport(4, trace.DeviceToHost, "coremidi", unrelatedParameter),
		rawRecordWithTransport(5, trace.DeviceToHost, "coremidi", observation),
	}
	if err := twin.ReplayAuthoritative(records); err != nil {
		t.Fatal(err)
	}
	got, _ := twin.PerformanceNameRaw()
	if !bytes.Equal(got, updated) {
		t.Fatalf("name = %q, want %q", got, updated)
	}
	bad := append([]byte(nil), observation...)
	bad[10] = 0x01
	if err := twin.ReplayAuthoritative([]trace.Record{
		rawRecord(4, trace.DeviceToHost, matchingIdentity),
		rawRecord(5, trace.DeviceToHost, bad),
	}); err == nil {
		t.Fatal("malformed name accepted")
	}
	got, _ = twin.PerformanceNameRaw()
	if !bytes.Equal(got, updated) {
		t.Fatalf("failed replay mutated state: %q", got)
	}
	wrongIdentity, _ := codec.EncodeIdentityReply(codec.IdentityReply{Model: codec.MontageM6, VersionOffsetTenths: 20})
	if err := twin.ReplayAuthoritative([]trace.Record{rawRecordWithTransport(6, trace.DeviceToHost, "coremidi", wrongIdentity)}); err == nil {
		t.Fatal("wrong-model identity accepted")
	}
	got, _ = twin.PerformanceNameRaw()
	if !bytes.Equal(got, updated) {
		t.Fatalf("wrong identity mutated state: %q", got)
	}
	identity, _ := codec.EncodeIdentityReply(codec.IdentityReply{Model: codec.MODXM6, VersionOffsetTenths: 12})
	if err := twin.ReplayAuthoritative([]trace.Record{rawRecordWithTransport(7, trace.DeviceToHost, "coremidi", identity)}); err != nil {
		t.Fatal(err)
	}
	identityFrames, err := twin.Apply(codec.IdentityRequest())
	if err != nil {
		t.Fatal(err)
	}
	reply, err := codec.DecodeIdentityReply(identityFrames[0])
	if err != nil || reply.VersionOffsetTenths != 12 {
		t.Fatalf("replayed identity = %+v, err = %v", reply, err)
	}
	if err := twin.ReplayAuthoritative([]trace.Record{rawRecordWithTransport(8, trace.DeviceToHost, "coremidi", observation)}); err == nil {
		t.Fatal("Performance name without preceding identity was accepted")
	}
	if err := twin.ReplayAuthoritative([]trace.Record{
		rawRecordAt(9, trace.DeviceToHost, "usb-midi", "device-1", matchingIdentity),
		rawRecordAt(10, trace.DeviceToHost, "coremidi", "device-1", observation),
	}); err == nil {
		t.Fatal("mixed-transport identity and Performance name were accepted")
	}
	if err := twin.ReplayAuthoritative([]trace.Record{
		rawRecordAt(11, trace.DeviceToHost, "coremidi", "device-1", matchingIdentity),
		rawRecordAt(12, trace.DeviceToHost, "coremidi", "device-2", observation),
	}); err == nil {
		t.Fatal("mixed-endpoint identity and Performance name were accepted")
	}
}

func rawRecord(sequence uint64, direction trace.Direction, data []byte) trace.Record {
	return rawRecordWithTransport(sequence, direction, "usb-midi", data)
}

func rawRecordWithTransport(sequence uint64, direction trace.Direction, transport string, data []byte) trace.Record {
	return rawRecordAt(sequence, direction, transport, "device-1", data)
}

func rawRecordAt(sequence uint64, direction trace.Direction, transport, endpoint string, data []byte) trace.Record {
	return trace.Record{
		Schema: trace.SchemaV0Alpha1, Type: trace.RawFrameType, Sequence: sequence,
		Metadata: map[string]string{"endpoint": endpoint},
		Raw:      &trace.RawFrame{Transport: transport, Direction: direction, Data: data},
	}
}
