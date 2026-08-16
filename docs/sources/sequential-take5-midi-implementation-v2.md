# Sequential Take 5 MIDI implementation source note

This adapter is based solely on **Sequential, _Take 5 MIDI Implementation_**,
PDF metadata title `Take 5 MIDI Implemenation`, 17 pages, created 2025-06-27,
at <https://sequential.com/wp-content/uploads/2025/07/Take-5-MIDI-Implementation_V2.pdf>.
The file name and published URL identify this as V2. It was retrieved on
2026-08-15.

Implemented, with the PDF page/table cited in package comments and tests:

- Universal non-realtime Device Inquiry request/reply (p. 14).
- Program and edit-buffer dump requests plus outer dump frames (pp. 15-16).
- 7-bit MS-bit packet helpers, using the packet rule printed on p. 17.
- Additional CCs 1--89 (pp. 4-6) and full NRPN messages for values whose
  ranges are explicit in the Control and Global NRPN tables (pp. 10-13).
- An in-memory current edit-buffer responder that accepts only documented
  request traffic and can restore its buffer from documented device-to-host
  edit-buffer dump frames.

Deliberate exclusions / fail-closed boundaries:

- No MIDI transport, port selection, global settings, program selection, or
  stored-program writes.
- No acceptance of program/edit-buffer dump frames as host-to-device writes.
  Page 1 says SysEx receives/transmits data including programs, but pp. 15-16
  specify the request/response frames without their exact receive/write
  semantics. Writes remain disabled pending hardware-backed safety evidence.
- No global-dump replay or global write. Page 16 expressly says the global
  dump is not recognized when received and that NRPN changes globals.
- The dump tables state complete SysEx lengths (4,695 program / 4,693 edit
  buffer bytes), hence a 4,688-byte packed payload. Page 17's eight-byte
  packet rule expands full packets to 4,102 unpacked bytes, while page 16
  calls the source data 4,096 bytes and provides no padding/truncation layout.
  The codec therefore preserves the exact 4,688-byte packed payload and
  exposes generic packet helpers only; it does not invent an edit-buffer
  parameter layout or claim a lossless 4,096-byte unpacking.
- NRPNs 9 and 14 have signed ranges but the document does not specify their
  two-byte signed representation; NRPN 30 is marked `n/a`; undocumented and
  ambiguous NRPNs are rejected.
- No checksum is implemented: pages 15-17 specify none.
