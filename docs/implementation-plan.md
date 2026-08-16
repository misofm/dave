# Implementation plan

## Objective

Dave should let an agent or human express a semantic hardware operation, inspect
the exact consequences, and execute it only when the device, profile, policy,
and requested verification strategy agree.

The architecture is proven when one request can move through this path without
special cases in the northbound API:

```text
semantic request
  -> profile target and capability resolution
  -> authorization and safety classification
  -> device/protocol encoding
  -> inspectable execution plan
  -> transport session
  -> explicit verification result
```

No layer may turn “bytes were sent” into “state was verified.”

## Workstreams

### Contracts

- Version device profiles and session envelopes independently.
- Keep the JSON Schema and Go validation behavior consistent.
- Model properties, actions, events, state scopes, transport bindings,
  constraints, provenance, and per-scope confidence.
- Define compatibility and migration rules before the first stable release.

### Protocol and device adapters

- Keep byte codecs pure and independent from device discovery or I/O.
- Require manufacturer documentation or declared trace provenance for every
  binding.
- Use golden vectors for requests, responses, checksums, packing, and invalid
  inputs.
- Put device-specific mode, pacing, and verification behavior in the adapter,
  not in agent prompts.

### Runtime and policy

- Resolve every request against a known profile target and state scope.
- Fail closed on unknown operations, constraints, addresses, firmware, or
  verification behavior.
- Separate planning, authorization, sending, application, and verification.
- Treat persistent writes, motors, calibration, diagnostics, and firmware as
  distinct policy classes.

### Transports

- Present MIDI, USB, OSC, and network implementations through a small duplex
  session interface.
- Preserve stable device identity across reconnects.
- Bound queues, message sizes, retries, timeouts, and output rate.
- Make raw transport access an explicit diagnostic capability, never an
  implicit fallback.

### Twins and traces

- Give each supported adapter a deterministic twin.
- Record timestamped semantic events and raw frames without conflating them.
- Redact device/user metadata where necessary.
- Replay into twins by default; physical replay requires a separate policy.

### Northbound APIs

- Keep the CLI and NDJSON API as the reference contract during `v0alpha`.
- Add MCP after the operation and error models are stable.
- Generate web interfaces from the same profile rather than a second device
  model.

## Milestones

### M0: contract scaffold

Status: complete.

- Device-profile schema and Go representation.
- Structural validation and example profile.
- Initial request, response, event, and verification envelopes.
- Architecture, language decision, and hardware shortlist.

### M1: deterministic dry-run planner

Status: complete.

Deliverables:

- semantic target and capability resolution;
- operation and state-scope validation;
- safety and authorization classification;
- MIDI 1.0 CC and NRPN codecs;
- Circuit Tracks patch-request/replacement codecs;
- deterministic plans containing ordered frames, pacing, preconditions,
  destructive classification, and verification requirements;
- a CLI command that prints the plan as JSON and never opens hardware.

Acceptance criteria:

- unsupported operations and unknown targets fail before encoding;
- persistent/destructive operations fail without explicit authorization;
- all byte values, MIDI channels, NRPN numbers, and SysEx data are range-checked;
- malformed or ambiguous profile bindings fail closed;
- identical profile plus request produces byte-for-byte identical JSON;
- plans distinguish unavailable evidence, operation responses/events, and
  target-specific `echo`, `readback`, or device-acknowledgement evidence;
- unit and golden-vector tests pass without connected hardware.

Delivered M1 boundary:

- verification links distinguish `not-specified`, `specified-uncompiled`, and
  `compiled`; Circuit Tracks current-patch replacement compiles a same-part
  readback request, bounded payload matcher, and explicit framework timeout;
- the persistent Circuit Tracks encoder is fixture-tested but deliberately not
  exposed by the example profile until a complete backup/readback workflow can
  be planned;
- there is no executor or physical transport, and planning acknowledgements
  cannot authorize I/O.

### M2: twins and trace contract

Status: complete.

- Import the reusable X-Touch semantic model behind a Dave adapter.
- Add a bounded Circuit Tracks patch/edit-buffer twin.
- Define versioned NDJSON trace recording, decoding, and simulator replay.
- Add fuzz targets for profile decoding, MIDI parsing, and vendor SysEx.
- Prove reconnect and authoritative-state replay in memory.

Hardware remains inaccessible in this milestone.

### M3: read-only physical sessions

Status: first CoreMIDI vertical slice software-complete; hardware/community
validation pending. Broader platform and backup work remains in progress.

- Implement CoreMIDI first, followed by Windows MIDI Services and ALSA.
- Discover endpoints and construct a stable device identity.
- Probe universal identity and adapter-specific firmware where supported.
- Monitor/decode input, request readable state, and create backups.
- Reject every write at the runtime policy boundary.

The transport-neutral runner, strict MIDI stream parser, native macOS CoreMIDI
driver, registered Circuit Tracks/Take 5 queries, Yamaha M identity-pinned
Performance-name/bulk reads, private bundle writer, and semantic offline
verifier are implemented. Every physical query step must compile through the
exact embedded profile into the fixed registered bytes.
The transport returns a native-callback high-water receipt so pre-send passive
frames cannot satisfy a query. CoreMIDI uses a conservative post-send ingress
barrier: a synchronous or extremely early callback can be excluded and cause
a timeout, but a callback that began before the native send cannot be accepted
as evidence. The driver deliberately has no generic send API. Windows MIDI
Services and ALSA remain future portability work; the next confidence boundary
for the implemented CoreMIDI path is a capture from physical hardware.

Compound reads and multi-frame collectors are software-complete. Their trace
evidence records per-step outbound order, transport high-water receipts,
accepted and rejected frames, and a cutoff for late shutdown callbacks.
Yamaha current-Performance bulk collection is bounded, checksum/address
validated, unordered, and atomic in the twin. Device number 0 is the only
registered bulk recipe until a nonzero-device checksum fixture exists.

Read-only support graduates only after trace comparison with the corresponding
twin.

### M4: volatile control

- Enable explicitly authorized edit-buffer and host-owned surface writes.
- Add device-specific pacing, coalescing, touch arbitration, and rate limits.
- Verify by ACK, echo, or readback where available; otherwise return
  `uncertain`, never `verified`.
- Test disconnects, busy devices, partial replies, duplicate events, and stale
  identity.

### M5: persistent writes

- Require an exact compatible identity and declared persistent-write support.
- Generate and verify a backup whenever the device supports reading the target.
- Present a semantic diff and exact wire plan before authorization.
- Require explicit opt-in that cannot be inherited from volatile-write access.
- Add recovery instructions and hardware/firmware-specific test evidence.

Firmware, calibration, and undocumented commands remain out of scope.

### M6: MCP and generated UI

- Expose profile discovery, state reads, planning, authorization, execution,
  backup, and restore as small MCP tools.
- Keep planning and execution separate tool calls.
- Generate constrained interfaces from value semantics and capability flags.
- Ensure the UI cannot synthesize capabilities absent from the profile.

## Adapter order

1. Existing X-Touch twin: runtime/output authority and physical-safety model.
2. Circuit Tracks: bounded packed patch plus CC/NRPN control.
3. Sequential Take 5: bounded identity, parameter-control, and opaque
   program/edit-buffer capture; semantic unpacking waits for unambiguous
   documentation or hardware evidence.
4. Yamaha MONTAGE M and MODX M: current workstation envelope, identity-pinned
   Performance name, and bounded device-0 multi-frame current-Performance
   capture. Implemented to the specification-validation boundary; physical
   traces are now required.
5. Roland FANTOM EX and Korg KRONOS remain deferred until the Yamaha vertical
   is hardware-validated and their documentation licenses are cleared for
   adapter development.
7. monome grid: OSC discovery/events and host-owned LED state.
8. Launch Control XL 3: current fixed control surface with query/reply features.
9. Push 2: raw USB framebuffer and host-owned surface state.
10. Electra One: transactional configuration and generated UI prior art.

## Definition of supported

Support is declared per device, firmware range, transport, and state scope.

- `spec-validated`: authoritative documentation plus golden/simulator tests;
- `trace-validated`: compared against real device or official-editor traces;
- `hardware-validated`: end-to-end tests on declared hardware and firmware.

A device is never simply “supported” without this matrix. A complete synth
patch adapter does not imply support for projects, samples, banks, globals, or
firmware.

## Release gates

Every adapter release requires:

- authoritative sources and documented coverage exclusions;
- schema and Go validation parity;
- golden positive and negative vectors;
- malformed, oversized, truncated, and out-of-range input tests;
- deterministic twin behavior;
- explicit timeout, pacing, acknowledgement, and retry rules;
- safety review for every new operation class;
- an adversarial review independent from the implementer.
