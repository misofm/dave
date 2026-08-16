# X-Touch twin provenance

This package is adapted from the `surface` simulator in `misofm/xtouch-cli`,
copyright 2026 Miso FM contributors and distributed under the MIT License in
the repository root.

Its Mackie Control mappings combine established MCU conventions with observed
X-Touch behavior. Controls marked `needs-hardware-validation` are deliberately
not presented as manufacturer-verified. Firmware update SysEx is rejected, and
host-state replay excludes configuration commands and touched-fader motors.
