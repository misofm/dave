# Apple CoreMIDI implementation provenance

The native macOS transport is implemented against Apple's CoreMIDI C API and
the SDK headers linked by cgo. Relevant primary references:

- [MIDI Services](https://developer.apple.com/documentation/coremidi/midi-services)
  for client, port, source connection, endpoint, and entity APIs;
- [`kMIDIPropertyUniqueID`](https://developer.apple.com/documentation/coremidi/kmidipropertyuniqueid)
  for the integer IDs assigned to devices, entities, and endpoints;
- [`MIDIEndpointRef`](https://developer.apple.com/documentation/coremidi/midiendpointref)
  for the source/destination relationship to an owning entity.

Dave publishes no transient catalog index as endpoint identity. It pairs a
source and destination only when both have nonzero unique IDs, share one
nonzero entity unique ID, and that entity has exactly one observed source and
one observed destination. Ambiguous and virtual endpoints without an owning
entity are omitted rather than paired by display name or list order.

The driver supports MIDI 1.0 byte streams only. Incoming packet bytes cross a
strict, bounded stream parser before listeners see complete messages. A query
reserves an ordered ingress ticket, waits every earlier callback, resets any
partial pre-query message, performs the native send, then publishes the
post-send ingress high-water as its conservative receipt. This excludes all
callbacks that began before the send, but deliberately also excludes a
synchronous or ultra-early response observed while the native send is in
progress. Listener callbacks must schedule queries and teardown after
returning; external query and close calls wait safely through an active
callback. CoreMIDI callback lifecycle, fragmentation, stable-ID behavior, and
response timing on shipping device drivers remain hardware/community
validation questions.
