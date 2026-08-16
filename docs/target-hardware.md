# Initial target hardware

The starting portfolio was selected using authoritative documentation,
round-trip support, semantic coverage, availability, testability, protocol
diversity, and documentation provenance.

## Synthesizers

### 1. Sequential Take 5

Strong bounded synth target. The official MIDI implementation provides
extensive NRPN controls plus program, edit-buffer, and global dump operations.
The current adapter deliberately preserves program/edit-buffer payloads as
opaque bytes because the published byte counts conflict and do not establish a
complete semantic unpacked layout.

- Source: [Take 5 MIDI Implementation V2](https://sequential.com/wp-content/uploads/2025/07/Take-5-MIDI-Implementation_V2.pdf)
- Initial claim: identity, parameter controls, and bounded opaque
  program/edit-buffer capture suitable for later hardware-backed semantics.
- Boundary: global dumps are not equivalent to writable global snapshots;
  globals are changed using individual NRPNs.

### 2. Novation Circuit Tracks

Best bounded packed-format target. The programmer reference defines the
340-byte patch structure, CC/NRPN mappings, edit-buffer dump requests, stored
patch writes, bank construction, and message pacing.

- Source: [Circuit Tracks Programmer's Reference V3](https://fael-downloads-prod.focusrite.com/customer/prod/downloads/circuit_tracks_programmer_s_reference_guide_v3.pdf)
- Initial claim: synth-patch twin only.
- Excluded: complete project, pattern, scene, sample, and Pack state.

### 3. Yamaha MONTAGE M and MODX M

Best current workstation starting point. Yamaha publishes versioned data lists
with the identity bytes, parameter requests and changes, bulk requests and
dumps, checksums, complete edit-buffer address maps, and separate family
tables. MONTAGE M and the newer MODX M share an M-generation SysEx envelope
without implying identical parameter layouts.

- [Yamaha manual library](https://usa.yamaha.com/products/contents/music_production/downloads/manuals/index.html)
- Initial claim: specification-validated identity, identity-pinned current
  Performance name, and device-0 current-Performance bulk capture; all are
  read-only.
- Software boundary: compound query causality, bounded unordered bulk
  collection, checksums, address/size scope, terminal footer, offline replay,
  and atomic twin updates are implemented. Physical firmware traces are now
  required to validate actual framing, timing, block selection, and nonzero
  device-number checksum behavior.

### Current workstation follow-ups

**Roland FANTOM 6/7/8 EX** is next. Roland publishes a current Parameter Guide
and MIDI Implementation for the EX family, making its address-based RQ1/DT1
surface a strong fit for a read-only scene/zone/tone twin. Silent request
failures, the size of the state graph, and model/firmware-specific engine
semantics make exact response correlation the first task.

- [FANTOM EX support and manuals](https://www.roland.com/us/products/fantom_7_ex/support/)

**Korg KRONOS** follows. Korg's current workstation download page publishes a
2025 MIDI Implementation archive and a current Parameter Guide. The initial
adapter should prove identity, mode, and one bounded read-only edit-buffer
scope before importing broader Program/Combination/Set List semantics.

- [KRONOS downloads](https://www.korg.com/us/support/download/product/0/988/)

The MOTIF XF remains a valuable legacy conformance fixture, but it is no longer
the lead workstation target.

## Control surfaces

The existing X-Touch model is baseline zero: it remains the primary motor,
touch-arbitration, display, and feedback-scheduling fixture.

### 1. monome grid

Best non-MIDI transport reference. The public `serialosc` protocol covers
discovery, connect/disconnect notifications, identity, dimensions, rotation,
key events, and host-controlled LED maps. Its output state is host-owned rather
than a persistent device configuration.

- [serialosc architecture](https://monome.org/docs/serialosc/)
- [OSC protocol](https://monome.org/docs/serialosc/osc/)
- Initial claim: discovery, event, and LED-framebuffer twin over OSC.

### 2. Ableton Push 2

Push 2 has one of the most detailed official raw-controller specifications:
MIDI input and output, LEDs, pads, calibration, touch strip, pedals, identity,
operating modes, and a USB framebuffer.

- Source: [official Push 2 interface repository](https://github.com/Ableton/push-interface)
- Boundary: it is discontinued, much output state is host-owned, and reserved
  commands can affect firmware or calibration and must remain unreachable.

### 3. Novation Launch Control XL 3

Best current conventional surface target. Its public programmer guide covers
surface events, LEDs, rings, encoder modes, touch, screens, DAW/standalone
modes, feature queries and replies, and several persistent settings.

- [Programmer reference](https://userguides.novationmusic.com/hc/en-gb/sections/27840433446546-Launch-Control-XL-3-programmer-s-reference-guide)
- [Feature controls](https://userguides.novationmusic.com/hc/en-gb/articles/27840466607890-Launch-Control-XL-3-feature-Controls)
- Boundary: the serialized format used by Components for all 16 Custom Modes is
  not publicly documented.

## Useful conformance fixtures

- **Electra One:** unusually rich JSON/SysEx prior art for ACK/NACK,
  transactions, subscriptions, preset/configuration transfer, persisted data,
  and atomic file operations via its
  [developer API](https://docs.electra.one/developers/midiimplementation.html).
- **Korg opsix:** valuable MIDI-CI discovery and subscription target, but its
  current Property Exchange surface does not expose a complete writable FM
  patch schema.
- **Launchpad Pro MK3:** strong Programmer-mode fixture, but persistent Custom
  Mode serialization is not public and overlaps Push 2 and monome.
