# Community hardware verification

Dave separates software confidence from hardware confidence so contributors do
not need to purchase every supported device.

An adapter progresses through three explicitly reported levels:

1. `spec-validated`: official documentation, strict codecs, golden vectors, and
   deterministic twin tests agree;
2. `trace-validated`: redacted frames captured from declared hardware and
   firmware replay successfully against the twin;
3. `hardware-validated`: the complete read-only conformance recipe passes on
   declared hardware and firmware. Prefer two independent reports before
   treating a firmware family as broadly validated.

## Safety boundary

The first community bundle format accepts only runs declaring `read-only`
mode. A bundle is evidence, not executable instructions: `dave conformance
verify` reads files, checks the manifest, exact profile identity, parsed NDJSON
probe trace, case claims, sizes, and SHA-256 digests, and never opens a MIDI or
USB endpoint.

Initial probes are limited to identity, documented state requests, and passive
input monitoring. They must not change programs, edit buffers, stored patches,
globals, calibration, or firmware. Volatile and persistent write recipes will
use separate future contracts and consent gates.

## Capture on macOS

Discovery is passive:

```sh
dave midi list
```

The command lists only a source/destination pair that CoreMIDI reports under
one unambiguous entity with stable unique IDs. Select that exact endpoint for a
registered query; arbitrary bytes are not accepted. Every step must compile
from the exact profile artifact into Dave's fixed read-only recipe. Compound
reads obtain a fresh causal receipt per step and stop if an earlier step fails:

```sh
dave conformance capture \
  --endpoint 'coremidi:entity:…:source:…:destination:…' \
  --profile examples/devices/novation.circuit-tracks.json \
  --query circuit-tracks.current-patch.synth1 \
  --firmware 1.2.2 \
  --output ./circuit-tracks-fw-1.2.2 \
  --license CC0-1.0 \
  --consent-to-share
```

Current registered query IDs are
`circuit-tracks.current-patch.synth1`,
`circuit-tracks.current-patch.synth2`, `take5.identity`,
`take5.edit-buffer`, `montage-m.identity`, `modx-m.identity`,
`montage-m.current-performance-name`, `modx-m.current-performance-name`,
`montage-m.current-performance-bulk`, and
`modx-m.current-performance-bulk`. The
output directory must not already exist. Dave creates
it with private permissions, writes the manifest last, replaces CoreMIDI
unique IDs with stable opaque aliases in raw metadata and the `probe.started`
record, and preserves
timeout/failure evidence. Patch bytes
are not automatically redactable without destroying the evidence, so the
explicit sharing consent and manual review are mandatory.

## Bundle layout

Each directory contains `dave-conformance.json` and the relative artifact paths
declared by it. The manifest records:

- the exact device profile ID and SHA-256;
- manufacturer, model, firmware, and transport, but no serial number;
- the Dave build/version and mandatory `read-only` mode;
- contributor consent and an evidence license;
- each artifact's role, media type, byte size, and SHA-256;
- each test case's outcome and evidence artifacts;
- a human-readable list of applied redactions.

Paths must be relative and cannot escape the bundle. Symlinks, oversized files,
unknown JSON fields, duplicate keys, undeclared evidence, and digest mismatches
fail closed. Every bundle includes exactly one profile, one trace, and one
typed evidence report. The profile ID, manufacturer, model, query capability,
transport direction, and compiled request bytes must agree. The report must be
identical to the terminal `probe.evidence` record, and every non-skipped case
must reference both artifacts. A matched response passes only when the whole
session completed without dropped frames.

Structured evidence is mandatory for every registered read, including a
single-step identity query. It binds each child to its exact outbound trace
sequence, fixed bytes, step index, transport high-water receipt, endpoint
alias, and every frame accepted or explicitly rejected by a fresh response
collector. An incomplete step records a semantic response-window boundary;
frames arriving later during listener shutdown remain in the trace but cannot
retroactively satisfy or invalidate the completed timeout/failure decision.
Offline replay must reach the same outcome.

For a first Yamaha bulk capture, keep MIDI Device Number at its device-0 wire
value and use, for example:

```sh
dave conformance capture \
  --endpoint 'coremidi:entity:…:source:…:destination:…' \
  --profile examples/devices/yamaha.modx-m.json \
  --query modx-m.current-performance-bulk \
  --firmware 3.00 \
  --output ./modx-m-fw-3.00-bulk \
  --license CC0-1.0 \
  --consent-to-share
```

Validate a received bundle offline:

```sh
dave conformance verify ./circuit-tracks-fw-1.2.2
```

Before publishing, inspect every artifact for names, filesystem paths, endpoint
labels, serial numbers, and project or patch content. Prefer deterministic test
patches created for Dave; never contribute personal sounds unless you intend to
license them with the bundle.

## Review and promotion

A report does not automatically change an adapter's support level. Reviewers
verify the profile digest, provenance, declared firmware, case coverage,
redactions, and trace replay. Failed cases remain useful evidence and must not
be removed from an otherwise valid run. Promotion records the bundle digest and
the exact supported scope; it never turns one successful edit-buffer read into
a claim about banks, projects, samples, globals, calibration, or firmware.
