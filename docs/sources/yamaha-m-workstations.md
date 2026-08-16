# Yamaha M workstation source note

The first Yamaha workstation slice is based only on current manufacturer data
lists:

- Yamaha, _MONTAGE M6 / MONTAGE M7 / MONTAGE M8x Data List_, H0:
  <https://usa.yamaha.com/files/download/other_assets/7/2172427/MONTAGE-M_data_list_En_H0.pdf>
- Yamaha, _MODX M6 / MODX M7 / MODX M8 Data List_, B0:
  <https://usa.yamaha.com/files/download/other_assets/9/2574209/MODX-M_data_list_En_B0.pdf>

The documents were retrieved and checked on 2026-08-16. The relevant MIDI
sections are pp. 211, 213--214, and 218--229. Dave stores facts and source
citations, not copies of Yamaha's parameter tables.

Implemented:

- the universal broadcast identity request;
- strict 15-byte identity replies with Yamaha manufacturer ID, fixed family
  code `00 41`, the documented two-byte model IDs for all six M-generation
  models, and the raw firmware-version offset byte;
- Yamaha's four-byte parameter-request envelope with device numbers 0--15;
- the current Performance name request at address `06 00 00 00`;
- strict current Performance name observations containing exactly 20 bytes,
  each either `00` or printable ASCII `20`--`7E`;
- identity-pinned physical current-Performance name capture on one endpoint;
- the current Performance edit-buffer bulk request at outer header address
  `04 04 00 00` for device number 0;
- strict bulk records with the documented `F0 43 0n 7F 1C ... 0D` envelope,
  14-bit byte count, four-byte address, checksum, and outer footer
  `05 04 00 00`;
- an exact address/data-size allowlist for the published current-Performance
  table, including a 3,004-byte maximum data block;
- a bounded collector that accepts documented unordered strict subsets,
  rejects duplicate/irrelevant blocks, and completes only at the outer footer;
- a deterministic read-only twin that atomically merges a completed bulk
  transaction and never applies a partial one.

The Performance-name response contains the shared Yamaha M envelope but no
MONTAGE/MODX model bytes. Dave therefore does not register it as a standalone
physical query: a one-query capture could attribute one family to the other.
Physical name capture uses an enforced same-endpoint identity preflight.
Authoritative twin replay likewise requires a matching identity record before
accepting a Performance-name observation. Identity and name records must use
the same trace transport and the same `endpoint` metadata when present. A
trace without endpoint metadata must already be validated as a single-endpoint
session before replay.

The bulk byte count is interpreted as four address bytes, data, and one
checksum byte; a complete record is therefore `byteCount + 9` bytes. Checksum
validation follows the manual: the low seven bits of Model ID + address + data
+ checksum must be zero. Device numbers other than zero remain disabled. The
manual's checksum wording and reports about nonzero-device frames are not
strong enough to choose a second formula without a physical fixture.

Documented but deliberately not exposed:

- internal Part/Common subgroup header/footer variants. The initial collector
  accepts only the outer whole-Performance transaction until captured evidence
  demonstrates when subgroup transactions are emitted.

Excluded:

- public parameter-change encoders and all volatile mutations;
- semantic interpretation of Performance, Part, operator, effect, motion,
  arpeggio, and control-assignment bytes beyond the fixed-width name;
- Live Set, Library, User memory, waveform, sample, and file state;
- persistent writes, calibration, diagnostics, and firmware.

MONTAGE M and MODX M share the outer SysEx group/model envelope, but their
parameter tables and field sizes are not assumed interchangeable. Dave uses a
shared envelope codec and separate device profiles; future semantic overlays
must remain family- and source-version-specific.
