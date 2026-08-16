---
name: Yamaha MONTAGE M hardware validation
about: Run Dave's bounded read-only conformance suite on a physical MONTAGE M
title: "Hardware validation: Yamaha MONTAGE M identity and current Performance"
labels: "hardware-validation, yamaha"
assignees: ""
---

## Goal

Validate Dave against a physical Yamaha MONTAGE M6, M7, or M8x while preserving enough evidence to reproduce every conclusion offline.

This session is limited to three registered, read-only queries:

- `montage-m.identity`
- `montage-m.current-performance-name`
- `montage-m.current-performance-bulk`

It must not test parameter writes, Store operations, firmware/service functions, calibration, file transfer, or arbitrary SysEx.

## What this session should answer

- Does the physical instrument return the documented MONTAGE M identity and firmware bytes?
- Does the identity-pinned Performance-name query return the name currently displayed by the instrument?
- Does a current Performance bulk request produce valid checksummed records, the documented header/footer, and only in-scope blocks?
- Are Dave's CoreMIDI framing, response ordering, timeout, and endpoint-correlation assumptions correct on real hardware?
- Can every successful or failed attempt be verified offline from its evidence bundle?

One successful run validates only the exact model, firmware, connection path, and settings recorded below. It does not establish support for all MONTAGE M firmware or configurations.

## Minimum useful session

Allow about 15–20 minutes:

1. Record non-sensitive hardware and software metadata.
2. Discover one unambiguous duplex CoreMIDI endpoint.
3. Capture and verify identity.
4. Capture and verify the current Performance name.
5. Capture and verify the current Performance bulk data with a 30-second timeout.
6. Copy all bundles off the test machine before disconnecting.

If more time is available, follow the repetition plan below. Do not broaden the protocol surface during the session.

## Safety and privacy prerequisites

- [ ] Use stable power and, preferably, a direct USB connection.
- [ ] Do not run the test during startup, shutdown, Store, file transfer, backup/restore, or firmware activity.
- [ ] Close DAWs, editors, librarians, MIDI monitors, and other applications that may talk to the instrument.
- [ ] Turn monitoring volume down before connecting or changing Performances.
- [ ] Record the displayed MIDI Device Number, but do not change it merely to make the test pass.
- [ ] Load or create a disposable Performance that the operator owns and is willing to share under the selected evidence license.
- [ ] Remove personal names and third-party or licensed commercial sound data from the disposable Performance.
- [ ] Do not paste raw `dave midi list` output into this public issue; it may contain endpoint identifiers.
- [ ] Stop immediately if the instrument changes state unexpectedly, shows a save prompt or error, disconnects, or produces sound unexpectedly.

The Performance-name and bulk bundles contain musical configuration data from the current Performance. Treat them as private until they have been reviewed and intentionally released.

## Session metadata

Record these values without including the serial number, raw CoreMIDI endpoint IDs, usernames, or local absolute paths:

- [ ] Model: MONTAGE M6 / M7 / M8x
- [ ] Displayed firmware version
- [ ] Displayed MIDI Device Number
- [ ] Disposable Performance name
- [ ] macOS version
- [ ] Mac architecture: Intel / Apple silicon
- [ ] Connection: direct USB / hub or dock model
- [ ] Dave commit: `git rev-parse HEAD`
- [ ] Go version: `go version`
- [ ] Date and timezone
- [ ] Any non-default MIDI, USB, or MIDI I/O Mode settings

## 1. Software preflight

From the Dave repository:

```sh
go version
git rev-parse HEAD
go test ./...
go test -race ./...
go vet ./...
go run ./cmd/dave profile validate examples/devices/yamaha.montage-m.json
go run ./cmd/dave plan \
  --profile examples/devices/yamaha.montage-m.json \
  --request examples/requests/montage-m-performance-name.json
go run ./cmd/dave plan \
  --profile examples/devices/yamaha.montage-m.json \
  --request examples/requests/montage-m-performance-bulk.json
```

Confirm that both plans are dry-run/non-executable plans. The current Performance bulk request must be exactly:

```text
F0 43 20 7F 1C 0D 04 04 00 00 F7
```

- [ ] All tests pass.
- [ ] Profile validation passes.
- [ ] Both plans remain read-only and fail closed.
- [ ] The bulk request bytes match exactly.

Stop if any preflight check fails. Do not improvise different SysEx on the hardware.

## 2. Discover the endpoint

Connect and finish booting the MONTAGE M, then run:

```sh
go run ./cmd/dave midi list
```

Select the single unambiguous duplex endpoint for the instrument. Keep the returned identifier private and set it only in the test shell:

```sh
ENDPOINT='coremidi:REPLACE_WITH_PRIVATE_ENDPOINT'
FIRMWARE='REPLACE_WITH_DISPLAYED_FIRMWARE'
```

- [ ] Exactly one intended duplex MONTAGE M endpoint is selected.
- [ ] No DAW or other MIDI client is using it.
- [ ] The endpoint identifier is not copied into this issue.

If the endpoint is missing, duplicated ambiguously, input-only, or output-only, record that fact and stop before sending a query.

## 3. Capture identity

Each output directory must be new and must not already exist.

```sh
go run ./cmd/dave conformance capture \
  --endpoint "$ENDPOINT" \
  --profile examples/devices/yamaha.montage-m.json \
  --query montage-m.identity \
  --firmware "$FIRMWARE" \
  --timeout 5s \
  --output ./montage-m-identity-01 \
  --license CC0-1.0 \
  --consent-to-share

go run ./cmd/dave conformance verify ./montage-m-identity-01
jq . ./montage-m-identity-01/evidence.json
```

Check:

- [ ] Offline verification succeeds, or the failed attempt is preserved and reported as failed.
- [ ] The decoded family/model identifies MONTAGE M rather than MODX M or another Yamaha product.
- [ ] The decoded version bytes can be compared with the displayed firmware without inventing a formatting rule.
- [ ] Dropped-frame count is zero.
- [ ] No unrelated relevant response was accepted.

Keep failed bundles. A timeout, wrong-model reply, malformed response, or close error is valuable evidence and must not be rewritten as a successful result.
If the trace contains a valid-looking reply that Dave rejects because it arrived during the native send and before the conservative post-send receipt, preserve it as a transport-boundary discrepancy.

## 4. Capture the current Performance name

Confirm the disposable Performance is still selected and its displayed name is recorded, then run:

```sh
go run ./cmd/dave conformance capture \
  --endpoint "$ENDPOINT" \
  --profile examples/devices/yamaha.montage-m.json \
  --query montage-m.current-performance-name \
  --firmware "$FIRMWARE" \
  --timeout 5s \
  --output ./montage-m-performance-name-01 \
  --license CC0-1.0 \
  --consent-to-share

go run ./cmd/dave conformance verify ./montage-m-performance-name-01
jq . ./montage-m-performance-name-01/evidence.json
```

Check:

- [ ] Evidence contains two ordered steps: identity first, then Performance name.
- [ ] Both steps use the same opaque endpoint alias.
- [ ] The model identity is MONTAGE M.
- [ ] The returned 20-byte name matches the instrument display after documented padding is removed.
- [ ] The name reply is causally after its request and was not stale or cross-endpoint traffic.
- [ ] Dropped-frame count is zero.

If the displayed MIDI Device Number is not `0` and this query is silent, preserve the failed bundle and record the setting. Do not retry by sending hand-edited device-number or parameter-change messages.

## 5. Capture the current Performance bulk data

Keep the same disposable Performance selected. Use the full 30-second bound for the first physical run:

```sh
go run ./cmd/dave conformance capture \
  --endpoint "$ENDPOINT" \
  --profile examples/devices/yamaha.montage-m.json \
  --query montage-m.current-performance-bulk \
  --firmware "$FIRMWARE" \
  --timeout 30s \
  --output ./montage-m-performance-bulk-01 \
  --license CC0-1.0 \
  --consent-to-share

go run ./cmd/dave conformance verify ./montage-m-performance-bulk-01
jq . ./montage-m-performance-bulk-01/evidence.json
```

Check:

- [ ] Identity completes before the bulk request is issued.
- [ ] A current Performance header at `04 04 00 00` is accepted.
- [ ] Every accepted bulk record has valid Yamaha framing, declared byte count, checksum, and bounded size.
- [ ] No duplicate address or out-of-scope block is accepted.
- [ ] The outer footer at `05 04 00 00` completes the collection.
- [ ] Dropped-frame count is zero.
- [ ] Offline verification reproduces the live result.

Record:

- Elapsed time from request to completion
- Total observed frames and accepted bulk records
- Total captured bulk bytes
- First and last accepted block addresses
- Whether unrelated MIDI traffic was interleaved
- Whether blocks arrived in address order

The official data list permits unordered and partial Performance blocks. Do not treat sorting or the presence of every possible block as an undocumented requirement.

## 6. Repetition plan, if time permits

Run these only after the minimum session succeeds or produces preserved failures:

- [ ] Repeat identity once into `montage-m-identity-02`.
- [ ] Repeat the same Performance bulk capture once into `montage-m-performance-bulk-02` and compare record counts, addresses, and timing.
- [ ] Manually select a second disposable Performance, record its displayed name, then repeat the name and bulk captures into new directories.
- [ ] With Dave stopped, disconnect/reconnect USB, rerun `dave midi list`, and repeat identity once to test stable endpoint resolution.
- [ ] If a capture times out, retry exactly once with the same command and preserve both bundles.

Do not use remaining time to probe unknown addresses, write parameters, invoke Store, or test while the instrument is busy.

## 7. Preserve and review artifacts

For every output directory:

- [ ] Run `dave conformance verify` before copying it.
- [ ] Review `manifest.json`, `evidence.json`, and the raw trace for unexpected private content.
- [ ] Confirm that serial numbers, raw endpoint IDs, usernames, and local paths are absent.
- [ ] Confirm that the Performance data is owned by the contributor and may be shared under the declared license.
- [ ] Do not edit individual bundle files; their digests bind the evidence. Recapture instead.
- [ ] Copy the complete directory off the test machine.
- [ ] Share privately for maintainer review first. Publish only if the contributor intentionally accepts the declared license.

## Results

Fill this in after the session. Do not include the serial number, raw endpoint identifier, a personal Performance name, or raw bulk data directly in the issue comment.

```text
Model:
Displayed firmware:
Displayed MIDI Device Number:
macOS / architecture:
Direct USB or hub:
Dave commit:

Identity: pass / preserved failure
Performance name: pass / preserved failure
Performance bulk: pass / preserved failure

Bulk elapsed time:
Bulk accepted record count:
Bulk captured bytes:
Bulk first/last address:
Observed frame count:
Dropped frame count:
Ambient MIDI traffic observed: yes / no
Blocks arrived in address order: yes / no

Bundle sharing location or maintainer contact:
Notes:
```

## Acceptance criteria

- [ ] All three registered read-only queries were attempted on a physical MONTAGE M.
- [ ] Every bundle, including failed attempts, is structurally verifiable offline.
- [ ] Identity is bound to the exact MONTAGE M family before private Performance data is accepted.
- [ ] Performance name and bulk either complete with zero dropped frames or produce a repeatable, preserved discrepancy.
- [ ] Connection path, firmware, device-number setting, timing, ordering, and frame counts are documented.
- [ ] A maintainer has reviewed the evidence before changing profile confidence or enabling any broader capability.

## Explicitly deferred

This issue does not authorize or validate:

- Nonzero Yamaha Device Number support for bulk requests
- Parameter-change or other write-shaped messages
- Persistent saves or Store operations
- Samples, files, libraries, backups, or restores
- Service, calibration, bootloader, or firmware operations
- General MONTAGE, MODX+, or older MODX compatibility
