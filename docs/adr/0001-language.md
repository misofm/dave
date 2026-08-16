# ADR 0001: Use Go for the first runtime

- Status: accepted for `v0alpha1`
- Date: 2026-08-15

## Context

The runtime will maintain long-lived sessions with MIDI, SysEx, USB, OSC, and
network devices while also serving a CLI, MCP, and generated interfaces. The
primary workload is control-plane I/O with documented pacing in milliseconds;
it is not audio-rate DSP running in a hard real-time callback.

The device schema and northbound wire contracts must remain independent of the
implementation language.

## Decision

Use **Go** for the first runtime and adapters. Keep device profiles, traces, and
session envelopes portable JSON so clients and future components can be written
in other languages.

## Comparison

| Criterion | Go | Rust | Zig |
| --- | --- | --- | --- |
| Existing X-Touch code reuse | Excellent | Rewrite | Rewrite |
| MCP status in August 2026 | Tier-1 official SDK | Official SDK, below Tier 1 | No official SDK |
| Cross-platform MIDI ecosystem | Adequate; platform bindings still required | Strongest of the three | Thin; likely C-library bindings |
| JSON, HTTP, and schema tooling | Excellent | Excellent | Basic to moderate |
| Long-lived concurrent sessions | Simple and mature | Powerful, more complex | Explicit, but more infrastructure work |
| Hard real-time or audio-thread use | Poor fit | Excellent fit | Excellent fit |
| C interoperability | Good through cgo | Good | Excellent |
| Single-binary delivery | Excellent | Excellent | Excellent |
| Language/toolchain stability | High | High | Pre-1.0 and still evolving |

The official Go SDK currently implements the current MCP protocol as a Tier-1
SDK. The official Rust SDK is credible and already supports the current
protocol, but is still categorized below Tier 1. Zig's cross-compilation and C
interoperability are excellent, but choosing it here would also mean building or
maintaining more of the MCP, MIDI, JSON Schema, and platform integration stack.

Sources:

- [Official MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk)
- [Official MCP Rust SDK](https://github.com/modelcontextprotocol/rust-sdk)
- [MCP 2026-07-28 SDK status](https://github.com/modelcontextprotocol/modelcontextprotocol/blob/main/blog/content/posts/2026-07-28-spec-ga/index.md)
- [Rust `midir` platform support](https://github.com/boddlnagg/midir)
- [Zig cross-compilation and C interoperability](https://ziglang.org/learn/overview/)

## Why the garbage collector is acceptable

The authoritative runtime must not execute inside an audio callback. MIDI and
SysEx processing can use bounded queues, preallocated buffers where useful, and
device-specific pacing. A rare runtime pause is a measurement and engineering
issue, but it is not sufficient reason to accept a substantially larger
ecosystem and implementation cost at this stage.

Motor control, firmware transfer, and bulk writes still require explicit rate
limits and state machines regardless of language. Rust or Zig would not remove
those protocol obligations.

## When Rust becomes the better choice

Reconsider Rust for the primary runtime if the project must:

- run inside a DAW, CLAP/VST/AU plugin, or audio callback;
- expose a stable embeddable native library to third parties;
- perform substantial MIDI 2.0, USB, or binary parsing in memory-constrained
  environments;
- share code with embedded targets using `no_std`;
- demonstrate that Go runtime pauses materially violate measured device timing.

Rust is the strongest alternative and would be preferable to Zig for a full
rewrite because its MIDI, USB, async, serialization, and MCP ecosystems are
already mature.

## Where Zig may fit

Zig is a good candidate for a narrowly bounded component when direct C ABI
integration, firmware tooling, unusual cross-compilation targets, or explicit
allocator control provides a measurable benefit. Examples include a
libremidi/libusb shim or embedded protocol probe.

Zig should not be introduced merely to make a codec “more systems-level.” Pure
wire codecs are already deterministic and straightforward to test in Go.

## Re-evaluation checkpoint

Revisit this decision after two real adapters and one non-MIDI transport exist.
Use evidence from:

- end-to-end timing and jitter;
- allocation and pause profiles;
- CoreMIDI, Windows MIDI Services, ALSA, USB, and OSC integration effort;
- MCP compatibility and maintenance burden;
- demand for embedding inside another native process.
