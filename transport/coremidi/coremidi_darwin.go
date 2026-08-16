//go:build darwin && cgo

package coremidi

/*
#cgo LDFLAGS: -framework CoreMIDI -framework CoreFoundation
#include <CoreMIDI/CoreMIDI.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

extern void goCoreMIDIRead(uintptr_t handle, MIDIPacketList *packets);

static void dave_read_proc(const MIDIPacketList *packets, void *readProcRefCon, void *srcConnRefCon) {
	(void)srcConnRefCon;
	goCoreMIDIRead((uintptr_t)readProcRefCon, (MIDIPacketList *)packets);
}

static OSStatus dave_object_unique_id(MIDIObjectRef object, SInt32 *out) {
	if (object == 0) return -1;
	return MIDIObjectGetIntegerProperty(object, kMIDIPropertyUniqueID, out);
}

static OSStatus dave_endpoint_info(int source, ItemCount index, SInt32 *uniqueID, SInt32 *entityUniqueID, char *name, size_t nameCapacity) {
	MIDIEndpointRef endpoint = source ? MIDIGetSource(index) : MIDIGetDestination(index);
	MIDIEntityRef entity = 0;
	OSStatus status;
	if (endpoint == 0) return -1;
	status = dave_object_unique_id((MIDIObjectRef)endpoint, uniqueID);
	if (status != noErr) return status;
	status = MIDIEndpointGetEntity(endpoint, &entity);
	if (status != noErr || entity == 0) return status == noErr ? -1 : status;
	status = dave_object_unique_id((MIDIObjectRef)entity, entityUniqueID);
	if (status != noErr) return status;
	if (nameCapacity > 0) {
		CFStringRef property = NULL;
		name[0] = '\0';
		if (MIDIObjectGetStringProperty((MIDIObjectRef)endpoint, kMIDIPropertyName, &property) == noErr && property != NULL) {
			CFStringGetCString(property, name, (CFIndex)nameCapacity, kCFStringEncodingUTF8);
			CFRelease(property);
		}
	}
	return noErr;
}

static MIDIEndpointRef dave_find_endpoint(int source, SInt32 uniqueID, SInt32 entityUniqueID) {
	ItemCount count = source ? MIDIGetNumberOfSources() : MIDIGetNumberOfDestinations();
	for (ItemCount index = 0; index < count; index++) {
		MIDIEndpointRef endpoint = source ? MIDIGetSource(index) : MIDIGetDestination(index);
		MIDIEntityRef entity = 0;
		SInt32 candidateID = 0;
		SInt32 candidateEntityID = 0;
		if (endpoint == 0) continue;
		if (dave_object_unique_id((MIDIObjectRef)endpoint, &candidateID) != noErr || candidateID != uniqueID) continue;
		if (MIDIEndpointGetEntity(endpoint, &entity) != noErr || entity == 0) continue;
		if (dave_object_unique_id((MIDIObjectRef)entity, &candidateEntityID) != noErr || candidateEntityID != entityUniqueID) continue;
		return endpoint;
	}
	return 0;
}

static OSStatus dave_open_driver(SInt32 sourceUniqueID, SInt32 destinationUniqueID, SInt32 entityUniqueID, uintptr_t handle,
	MIDIClientRef *outClient, MIDIPortRef *outInput, MIDIPortRef *outOutput, MIDIEndpointRef *outSource, MIDIEndpointRef *outDestination) {
	OSStatus status;
	MIDIClientRef client = 0;
	MIDIPortRef input = 0;
	MIDIPortRef output = 0;
	MIDIEndpointRef source = dave_find_endpoint(1, sourceUniqueID, entityUniqueID);
	MIDIEndpointRef destination = dave_find_endpoint(0, destinationUniqueID, entityUniqueID);
	if (source == 0 || destination == 0) return -1;
	status = MIDIClientCreate(CFSTR("Dave Read-Only"), NULL, NULL, &client);
	if (status != noErr) return status;
	status = MIDIInputPortCreate(client, CFSTR("Dave Read-Only Input"), dave_read_proc, (void *)handle, &input);
	if (status != noErr) goto fail;
	status = MIDIOutputPortCreate(client, CFSTR("Dave Read-Only Query"), &output);
	if (status != noErr) goto fail;
	status = MIDIPortConnectSource(input, source, NULL);
	if (status != noErr) goto fail;
	*outClient = client;
	*outInput = input;
	*outOutput = output;
	*outSource = source;
	*outDestination = destination;
	return noErr;
fail:
	if (input != 0) MIDIPortDispose(input);
	if (output != 0) MIDIPortDispose(output);
	if (client != 0) MIDIClientDispose(client);
	return status;
}

static OSStatus dave_close_driver(MIDIClientRef client, MIDIPortRef input, MIDIPortRef output, MIDIEndpointRef source) {
	OSStatus first = noErr;
	OSStatus status;
	if (input != 0 && source != 0) {
		status = MIDIPortDisconnectSource(input, source);
		if (status != noErr && first == noErr) first = status;
	}
	if (input != 0) {
		status = MIDIPortDispose(input);
		if (status != noErr && first == noErr) first = status;
	}
	if (output != 0) {
		status = MIDIPortDispose(output);
		if (status != noErr && first == noErr) first = status;
	}
	if (client != 0) {
		status = MIDIClientDispose(client);
		if (status != noErr && first == noErr) first = status;
	}
	return first;
}

static OSStatus dave_send_query(MIDIPortRef port, MIDIEndpointRef destination, const Byte *data, size_t length) {
	const size_t chunkSize = 256;
	for (size_t offset = 0; offset < length; ) {
		size_t chunk = length - offset;
		MIDIPacketList list;
		MIDIPacket *packet;
		if (chunk > chunkSize) chunk = chunkSize;
		packet = MIDIPacketListInit(&list);
		packet = MIDIPacketListAdd(&list, sizeof(list), packet, 0, (ByteCount)chunk, data + offset);
		if (packet == NULL) return -1;
		OSStatus status = MIDISend(port, destination, &list);
		if (status != noErr) return status;
		offset += chunk;
	}
	return noErr;
}

static size_t dave_packet_data_size(const MIDIPacketList *packets, size_t maximum) {
	if (packets == NULL || packets->numPackets == 0 || packets->numPackets > 4096) return 0;
	const MIDIPacket *packet = &packets->packet[0];
	size_t total = 0;
	for (UInt32 index = 0; index < packets->numPackets; index++) {
		if ((size_t)packet->length > maximum - total) return 0;
		total += packet->length;
		packet = MIDIPacketNext(packet);
	}
	return total;
}

static void dave_copy_packet_data(const MIDIPacketList *packets, Byte *out) {
	const MIDIPacket *packet = &packets->packet[0];
	for (UInt32 index = 0; index < packets->numPackets; index++) {
		memcpy(out, packet->data, packet->length);
		out += packet->length;
		packet = MIDIPacketNext(packet);
	}
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/misofm/dave/transport"
	"github.com/misofm/dave/transport/midi1stream"
)

var (
	driversByHandle sync.Map
	nextHandle      atomic.Uint64
)

// ListEndpoints returns bounded, duplex-only endpoints paired by stable
// CoreMIDI entity and endpoint unique IDs. It never uses a list index as an
// externally visible identity.
func ListEndpoints() ([]Descriptor, error) {
	sources, err := listNativeEndpoints(true)
	if err != nil {
		return nil, err
	}
	destinations, err := listNativeEndpoints(false)
	if err != nil {
		return nil, err
	}
	return pairDuplex(sources, destinations)
}

func listNativeEndpoints(source bool) ([]nativeEndpoint, error) {
	var count C.ItemCount
	if source {
		count = C.MIDIGetNumberOfSources()
	} else {
		count = C.MIDIGetNumberOfDestinations()
	}
	if int(count) > MaxEndpoints {
		return nil, fmt.Errorf("CoreMIDI endpoint catalog exceeds %d entries", MaxEndpoints)
	}
	result := make([]nativeEndpoint, 0, int(count))
	for index := C.ItemCount(0); index < count; index++ {
		var uniqueID, entityID C.SInt32
		var name [256]C.char
		kind := C.int(0)
		if source {
			kind = 1
		}
		if status := C.dave_endpoint_info(kind, index, &uniqueID, &entityID, &name[0], C.size_t(len(name))); status != C.noErr {
			// An endpoint can disappear while the registry is enumerated. It is
			// omitted rather than paired using stale list position information.
			continue
		}
		result = append(result, nativeEndpoint{UniqueID: int32(uniqueID), EntityUniqueID: int32(entityID), Name: C.GoString(&name[0])})
	}
	return result, nil
}

// Driver implements transport.ReadOnly for one paired CoreMIDI entity.
// It exposes no generic send or write operation.
type Driver struct {
	sender     serializedSender
	descriptor Descriptor
	parser     *midi1stream.Parser
	lifecycle  *driverLifecycle
	ingress    *orderedIngress

	client      C.MIDIClientRef
	input       C.MIDIPortRef
	output      C.MIDIPortRef
	source      C.MIDIEndpointRef
	destination C.MIDIEndpointRef
	handle      uintptr
}

// Open validates a descriptor and re-resolves its unique IDs immediately
// before creating CoreMIDI ports, so stale catalog positions are never used.
func Open(descriptor Descriptor) (*Driver, error) {
	if err := validateDescriptor(descriptor); err != nil {
		return nil, err
	}
	parser, err := midi1stream.New(midi1stream.Config{MaxMessageBytes: transport.MaxFrameBytes})
	if err != nil {
		return nil, err
	}
	driver := &Driver{descriptor: descriptor, parser: parser, lifecycle: newDriverLifecycle(), ingress: newOrderedIngress()}
	driver.handle = uintptr(nextHandle.Add(1))
	if driver.handle == 0 {
		driver.handle = uintptr(nextHandle.Add(1))
	}
	driversByHandle.Store(driver.handle, driver)

	status := C.dave_open_driver(
		C.SInt32(descriptor.SourceUniqueID),
		C.SInt32(descriptor.DestinationUniqueID),
		C.SInt32(descriptor.EntityUniqueID),
		C.uintptr_t(driver.handle),
		&driver.client,
		&driver.input,
		&driver.output,
		&driver.source,
		&driver.destination,
	)
	if status != C.noErr {
		driversByHandle.Delete(driver.handle)
		return nil, statusError("open CoreMIDI driver", status)
	}
	return driver, nil
}

// OpenEndpoint re-enumerates the live CoreMIDI registry and opens only the
// descriptor whose stable endpoint string matches exactly.
func OpenEndpoint(endpoint transport.Endpoint) (*Driver, error) {
	descriptors, err := ListEndpoints()
	if err != nil {
		return nil, err
	}
	for _, descriptor := range descriptors {
		if descriptor.Endpoint == endpoint {
			return Open(descriptor)
		}
	}
	return nil, fmt.Errorf("CoreMIDI endpoint %q is not available as a duplex pair", endpoint)
}

func (d *Driver) Descriptor() Descriptor {
	if d == nil {
		return Descriptor{}
	}
	return d.descriptor
}

// Listen installs one listener. CoreMIDI input is already connected by Open,
// but Query refuses to issue a byte until this listener has been registered.
// The returned Subscription must be closed outside its listener callback.
// Close is a synchronization barrier and therefore waits for an active
// callback to finish.
func (d *Driver) Listen(ctx context.Context, endpoint transport.Endpoint, listener transport.Listener) (transport.Subscription, error) {
	if d == nil || listener == nil {
		return nil, errors.New("CoreMIDI driver and listener are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if endpoint != d.descriptor.Endpoint {
		return nil, fmt.Errorf("endpoint %q does not match selected CoreMIDI endpoint %q", endpoint, d.descriptor.Endpoint)
	}
	closed, installed := d.lifecycle.install(listener)
	if closed {
		return nil, errors.New("CoreMIDI driver is closed")
	}
	if !installed {
		return nil, errors.New("CoreMIDI driver already has a listener")
	}
	return &subscription{driver: d}, nil
}

// Query accepts one immutable transport.Query only. It refuses raw messages,
// destination aliases, and queries issued before Listen has attached. It also
// must not be called from the listener callback: a synchronous virtual-
// CoreMIDI reply can re-enter ordered ingress. Queue it until the callback
// returns. External callers may safely issue the next query while a callback
// is unwinding.
func (d *Driver) Query(ctx context.Context, query transport.Query) (transport.QueryReceipt, error) {
	if d == nil {
		return transport.QueryReceipt{}, errors.New("CoreMIDI driver is required")
	}
	if err := ctx.Err(); err != nil {
		return transport.QueryReceipt{}, err
	}
	if !query.AdapterValidated() || query.Endpoint() != d.descriptor.Endpoint {
		return transport.QueryReceipt{}, errors.New("query is not registered for the selected CoreMIDI endpoint")
	}
	data := query.Bytes()
	if len(data) == 0 || len(data) > transport.MaxFrameBytes {
		return transport.QueryReceipt{}, errors.New("query has invalid byte length")
	}
	// Serialize whole logical frames. A SysEx query larger than a CoreMIDI
	// packet is sent in several native chunks, which must not interleave with
	// any other trusted query.
	var (
		status  C.OSStatus
		sendErr error
		receipt transport.QueryReceipt
	)
	d.sender.run(func() {
		if err := ctx.Err(); err != nil {
			sendErr = err
			return
		}
		permission, preparationTicket := d.lifecycle.beginSend()
		switch permission {
		case sendClosed:
			sendErr = errors.New("CoreMIDI driver is closed")
			return
		case sendWithoutListener:
			sendErr = errors.New("CoreMIDI listener must be attached before query")
			return
		}
		defer d.lifecycle.finishSend()
		// First drain callbacks that began before send preparation and discard
		// any partial MIDI message they left in the stream parser.
		d.ingress.enter(preparationTicket)
		_ = d.parser.Reset()
		d.ingress.leave()
		// Recheck after the potentially blocking preparation barrier. If
		// cancellation wins here, no physical MIDI message has been issued.
		if err := ctx.Err(); err != nil {
			sendErr = err
			return
		}
		status = C.dave_send_query(d.output, d.destination, (*C.Byte)(unsafe.Pointer(&data[0])), C.size_t(len(data)))
		if status != C.noErr {
			return
		}
		// Establish the evidence boundary after the native send returns. A
		// callback that began in the pre-send scheduling gap, or synchronously
		// during MIDISend, receives an earlier ticket and is conservatively
		// excluded. The ordered barrier waits for those callbacks, then resets
		// partial parser state before any eligible later callback can parse.
		boundary := d.lifecycle.reserveSendBoundary()
		receipt.PriorInboundSequence = boundary
		d.ingress.enter(boundary)
		_ = d.parser.Reset()
		d.ingress.leave()
	})
	if sendErr != nil {
		return transport.QueryReceipt{}, sendErr
	}
	if status != C.noErr {
		return transport.QueryReceipt{}, statusError("send CoreMIDI read-only query", status)
	}
	// Once MIDISend succeeds the physical action must remain represented in
	// the trace even if the caller cancels in the return path. The runner will
	// apply cancellation while waiting for response evidence.
	return receipt, nil
}

// Close disconnects the input port, waits for the full native-packet use and
// listener-dispatch window, disposes ports/client, then removes callback
// routing. It must not be called from the listener itself because it waits for
// that callback to return.
func (d *Driver) Close() error {
	if d == nil {
		return nil
	}
	if d.lifecycle.beginClose() == closeAlready {
		return nil
	}
	d.lifecycle.waitIdle()
	client, input, output, source := d.client, d.input, d.output, d.source
	d.client, d.input, d.output, d.source, d.destination = 0, 0, 0, 0, 0
	// C retains only this integer handle. Remove its Go routing before native
	// disposal so callbacks concurrent with disconnect become harmless misses.
	driversByHandle.Delete(d.handle)
	status := C.dave_close_driver(client, input, output, source)
	if status != C.noErr {
		return statusError("close CoreMIDI driver", status)
	}
	return nil
}

type subscription struct {
	driver *Driver
	mu     sync.Mutex
	closed bool
}

func (s *subscription) Close() error {
	if s == nil || s.driver == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if err := s.driver.lifecycle.detachListener(); err != nil {
		return err
	}
	s.closed = true
	return nil
}

// receiveLocked parses and dispatches one copied native packet while
// orderedIngress is held by goCoreMIDIRead.
func (d *Driver) receiveLocked(sequence, generation uint64, data []byte) {
	messages, err := d.parser.Push(data)
	if err != nil || len(messages) == 0 {
		return
	}
	listener, dispatch := d.lifecycle.beginDispatch(generation)
	if !dispatch {
		return
	}
	defer d.lifecycle.finishDispatch()
	for _, message := range messages {
		listener(transport.Frame{Endpoint: d.descriptor.Endpoint, Data: append([]byte(nil), message...), Sequence: sequence})
	}
}

//export goCoreMIDIRead
func goCoreMIDIRead(handle C.uintptr_t, packets *C.MIDIPacketList) {
	value, exists := driversByHandle.Load(uintptr(handle))
	if !exists {
		return
	}
	driver := value.(*Driver)
	// Ownership begins before examining the native packet list. Close waits for
	// this lifecycle reference, so CoreMIDI cannot dispose callback memory while
	// this function is validating or copying it.
	sequence, generation, accepted := driver.lifecycle.beginCallback()
	if !accepted {
		return
	}
	defer driver.lifecycle.finishCallback()
	driver.ingress.enter(sequence)
	defer driver.ingress.leave()
	if packets == nil {
		return
	}
	size := C.dave_packet_data_size(packets, C.size_t(transport.MaxFrameBytes))
	if size == 0 || size > C.size_t(transport.MaxFrameBytes) {
		return
	}
	data := make([]byte, int(size))
	C.dave_copy_packet_data(packets, (*C.Byte)(unsafe.Pointer(&data[0])))
	driver.receiveLocked(sequence, generation, data)
}

func statusError(operation string, status C.OSStatus) error {
	return fmt.Errorf("%s: CoreMIDI OSStatus %d", operation, int32(status))
}

var _ transport.ReadOnly = (*Driver)(nil)
