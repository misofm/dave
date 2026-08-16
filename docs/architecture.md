# Architecture

## Language decision

Go remains the right primary language for the runtime. The deciding factor is
not CLI ergonomics; it is the need to hold a long-lived, authoritative session
with hardware while handling multiple asynchronous failure modes.

| Concern | Go | TypeScript |
| --- | --- | --- |
| Single native binary | Excellent | Requires packaging or a runtime |
| MIDI/USB/OSC concurrency | Excellent | Good, but library/runtime dependent |
| Deterministic simulation | Excellent | Good |
| Web UI and WebMIDI | Indirect | Excellent |
| MCP and JSON-RPC | Excellent | Excellent |
| Generated interfaces | Serve or generate assets | Excellent |

The recommended split is therefore:

- **Go:** daemon, CLI, transports, protocol codecs, device sessions, digital
  twins, scheduling, safety policy, tracing, and MCP server;
- **JSON Schema and JSON:** device profiles, capabilities, UI hints, fixtures,
  traces, and request/response contracts;
- **TypeScript:** an optional SDK, browser transport, and on-demand interface
  renderer built from the same profiles.

Python should be supported as a client, not required in the core runtime. It is
useful for research and notebooks but less attractive for distributing the
authoritative hardware process.

## Layers

### Device profile

A profile describes semantic properties, actions, events, state scopes,
protocol bindings, constraints, sources, and confidence. Profiles describe
facts; they do not open devices or perform I/O.

### Protocol adapter

An adapter encodes and decodes one wire protocol. Examples include MIDI CC,
NRPN, Yamaha parameter-change SysEx, Roland RQ1/DT1, MCU, vendor SysEx, OSC, and
USB bulk frames. Codecs should be pure and heavily fixture-tested.

### Device session

A session owns discovery, identity, current mode, pacing, correlation, retries,
subscriptions, desired state, observed state, reconnect, and verification.
This is where a silent device response is distinguished from a positive ACK.

### Safety policy

Policy classifies operations before encoding. At minimum:

- volatile preview;
- persistent program write;
- bank or global replacement;
- physical movement;
- calibration or diagnostic mutation;
- firmware operation.

Persistent or physical operations can require explicit planning
acknowledgements, pre-operation backup, compatible identity, and post-operation
verification. An acknowledgement in request JSON is never authority to perform
I/O; a future executor must obtain separate, plan-bound authorization.

### Digital twin

Each adapter should have a deterministic twin that implements the documented
device-facing contract. The twin is not proof that real firmware behaves
identically; confidence remains `spec-validated` until traces and hardware tests
are available.

### Northbound APIs

The semantic runtime can be exposed through:

- an MCP server for discovery and tool calls;
- a versioned NDJSON session for subprocesses and tests;
- an HTTP/WebSocket API for generated interfaces;
- a human CLI for inspection, backup, diff, preview, and apply.

MCP is an integration surface, not the device schema itself. Keeping the schema
independent lets other agent protocols and ordinary applications use it.

## Request lifecycle

An operation may eventually move through:

```text
requested -> planned -> independently authorized -> encoded -> sent
                                                    |          |
                                                    |          +-> timed-out / uncertain
                                                    +-> applied -> verified / rejected
```

The semantic mutation lifecycle currently stops after `planned`: it emits
inspectable frames with `executable: false`, and no plan can acquire a
transport handle. A separate M3 evidence runner owns a deliberately narrower
`ReadOnly` transport. It can pass only adapter-registered query values—never a
plan frame or caller-supplied byte slice—to CoreMIDI, and records the response
in a bounded trace. Each send returns the transport's inbound high-water mark;
only a later native callback sequence can satisfy the query, so a passive frame
from the pre-send window cannot be mistaken for its response. This separation
prevents the capture tool from becoming an accidental mutation executor.

Verification methods are explicit:

- device ACK/NACK with protocol-defined correlation;
- correlated response;
- read-after-write with an exact comparison strategy;
- correlated echoed event;
- trace observation;
- elapsed documented delay, reported as unverified rather than assumed true.

“Sent without an error” must never be reported as “verified.” Scope-wide
readability is also insufficient: write verification must name evidence for the
specific target.

## State model

Profiles declare capabilities independently for these scopes:

```text
runtime | edit-buffer | stored-program | bank | global |
project | assets | calibration | firmware
```

Each scope declares:

```text
operations: observe | query | set-volatile | write-persistent |
            subscribe | verify | enumerate | backup | restore

authority: host-owned | device-owned | inferred
```

This prevents a host-owned LED framebuffer, a synth edit buffer, and an entire
workstation backup from being misrepresented as the same kind of device state.
