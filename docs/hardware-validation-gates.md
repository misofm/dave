# Hardware validation gates

The codebase has deterministic software evidence, but a twin cannot prove how
shipping firmware behaves. These are the remaining questions that require a
physical device or a trustworthy capture from one.

## Evidence rules

- Start with identity and documented query traffic only.
- Record the exact model, firmware, transport, profile digest, Dave build, and
  every raw frame in a bounded trace.
- Remove serial numbers, endpoint names, filesystem paths, and personal patch
  content before publishing.
- Preserve failed and timed-out cases; silence is evidence, not success.
- Prefer two independent contributors for a firmware family.
- Do not promote a scope beyond the cases actually exercised.

The offline bundle verifier is described in
[community-verification.md](community-verification.md). It accepts only
`read-only` evidence in the current contract. The macOS CoreMIDI discovery,
registered-query capture, automatic endpoint-metadata redaction, and offline
verification commands are implemented; actual device responses are now the
boundary.

## Novation Circuit Tracks

Read-only community capture can resolve:

- whether Synth 1 and Synth 2 current-patch requests return the documented
  350-byte replacement frame on current firmware;
- response latency and behavior while the unit is busy;
- whether USB MIDI delivers a response as one SysEx message or fragmented
  packets that the transport must reassemble;
- whether repeated requests require more than the documented 20 ms spacing.

Volatile replacement remains a separate, opt-in hardware phase. It must verify
same-part 340-byte readback, disconnect behavior, and stale/echoed response
handling. Stored-patch writes remain disabled until a complete backup and
recovery workflow exists.

## Sequential Take 5

Read-only community capture can resolve:

- universal identity bytes for each tested OS version;
- exact edit-buffer and program-dump lengths and response latency;
- the apparent documentation conflict where a 4,693-byte edit-buffer frame
  implies 4,688 packed bytes (586 complete packets / 4,102 unpacked bytes),
  while the manual describes 4,096 source bytes;
- the relationship between request program numbers 0--127 and the program-dump
  address fields printed as bank 0--15 and program 1--16;
- padding or reserved-byte behavior without assigning undocumented semantics.

Program/edit-buffer writes, global changes, and stored-program changes remain
disabled. A capture should use a deliberately disposable initialized patch,
not a contributor's personal program.

## Yamaha MONTAGE M and MODX M

The identity-pinned name and bulk queries can resolve:

- exact identity replies for MONTAGE M6/M7/M8x and MODX M6/M7/M8 firmware
  versions, including the raw version-offset byte;
- identity response latency and behavior while the instrument is changing
  Performances;
- whether USB MIDI callbacks contain one complete SysEx message or fragments
  that the transport parser must reassemble.

The current Performance-name request at address `06 00 00 00` is registered as
a compound physical read. Dave must first match the selected MONTAGE M or MODX
M family identity, then obtains a fresh conservative post-send transport
high-water receipt for the name request on the same endpoint. Offline
verification replays both steps and rejects stale, reordered, cross-endpoint,
or unbound frames. A synchronous or ultra-early response observed during the
native send is deliberately ineligible and should be preserved as a hardware
validation discrepancy rather than weakened into accepted evidence.

The device-0 current-Performance bulk request at header `04 04 00 00` is also
an identity-pinned compound read. Its software collector validates the manual's
byte-count/checksum formula, published block sizes, unordered partial blocks,
duplicate rejection, 16,384-record / 32 MiB transaction limits, and footer
completion. Hardware evidence must now determine:

- whether current firmware uses the implemented byte-count interpretation;
- the actual block selection/order and whether outer header/footer are always
  emitted for a whole-Performance request;
- response latency and any required inter-message timeout policy;
- whether CoreMIDI's conservative post-send boundary ever excludes a valid
  ultra-early response, requiring a documented retry or timeout adjustment;
- whether ambient parameter notifications interleave with bulk records;
- the nonzero-device checksum behavior, which remains disabled;
- firmware-specific table differences between the cited Data List revisions.

Parameter changes and all writes remain unreachable.

## Behringer X-Touch

The existing model is partly empirical MCU behavior. Hardware reports should
focus on:

- controls marked `needs-hardware-validation`, especially footswitches, relay,
  expression, and strip colors;
- firmware/version reply shape across X-Touch revisions;
- meter decay timing and refresh behavior;
- touch reporting and confirmation that motor commands are suppressed while a
  fader is touched;
- reconnect replay ordering for LEDs, rings, LCD, meters, digits, and untouched
  faders.

Firmware update, calibration, and diagnostic messages are out of scope. Motor
tests require a separate physical-safety consent gate and cannot be submitted
as a `read-only` bundle.

## Transport boundary

Before any adapter becomes `trace-validated`, the physical session itself must
demonstrate:

- stable endpoint identity rather than reliance on a transient list index;
- listener installation before a query is sent;
- a transport-level causal boundary that excludes callbacks begun before send;
- complete and bounded SysEx reassembly;
- copied callback buffers, bounded queues, cancellation, and reconnect cleanup;
- timeout and overflow results reported as uncertain or failed, never verified;
- exact correlation to the requested device and target.

Until those facts are captured, Dave reports these adapters as
`spec-validated` only.

These questions do not require the project maintainers to own every device.
A community contributor can run the bounded capture command, inspect the
private result, and share the directory. One valid bundle establishes evidence
only for its exact profile, model, firmware, transport, query, and response;
two independent reports are preferred before promoting a firmware family.
