# Changelog

## [0.1.0] - 2026-12-23

First version.

### Added

- Server for AMBE-3000 sticks (ThumbDV, DV3000U) over UDP, for programs that use an AMBEserver
- Web control panel with settings and live status
- Software vocoder for DMR, YSF and NXDN, installed from the panel
- The three channels of a DVstick 33, for three clients at once
- Several encoders at once, sticks and software vocoders, on one UDP port or on several
- Sticks and their speed are found automatically
- A clean chip for each new client
- Recovery when the stick is unplugged or stops answering
- Debian packages for arm64, amd64 and armhf, with a systemd service
- Apt repository and install page
