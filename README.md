# ambe-server

Puts a DVSI AMBE-3000 vocoder chip on a USB stick or serial board (ThumbDV, DV3000U) on the network over UDP, so that a program on another computer can code and decode digital voice with it. It speaks the protocol of other AMBEserver programs: one UDP datagram carries the chip's own packets, and each answer comes back in a datagram of its own.

It is a single program written in Go, with a systemd service, for Debian 12 and 13 and Raspberry Pi OS (arm64, amd64, armhf).

## Install

On the computer the stick is plugged into:

```bash
curl -fsSL https://w1jar.github.io/ambe-server/install.sh | sudo sh
```

More, including a setup without the script, is on the [install page](https://w1jar.github.io/ambe-server/).

## Settings

They are in `/etc/default/ambe-server`. After a change, run `sudo systemctl restart ambe-server`.

| Setting | Option | Default | Meaning |
| --- | --- | --- | --- |
| `DEVICE` | `-device` | `/dev/ttyUSB0` | Serial port of the stick. A name under `/dev/serial/by-id/` stays the same whichever USB port it is in. |
| `BAUD` | `-baud` | `460800` | Speed of the port. Some sticks run at 230400. |
| `LISTEN` | `-listen` | `:2460` | UDP address and port. `127.0.0.1:2460` lets in only programs on the same computer. |
| `IDLE` | `-idle` | `10s` | How long a client must be quiet before another one gets the chip. |

The log (`journalctl -u ambe-server`) names the chip once it answers, and says who uses it.

**There is no password.** Anyone who can reach the port can use the chip. Keep it inside your own network.

## Good to know

- **One client at a time.** The chip has one encoder and one decoder. Packets from others are ignored until the client has been quiet for `IDLE`. A client that restarts gets the chip back at once if it begins with a reset, as nodespot does.
- **A new client finds the chip just reset**, with parity fields off, and has to set its rate. So does a client that comes back after somebody else used the chip, or after the stick was unplugged. Audio that is only noise is the sign of a client that did not set the rate again: restart it.
- **The stick may come and go.** The server opens it again when it is back, and resets a chip that has stopped answering.

## Build

Go 1.24 or later.

```bash
make build
```

```bash
make test
```

`make debs` builds the packages for all three architectures into `dist/`.

## License

[GPL-3.0](LICENSE). You need your own AMBE-3000 chip; this program contains no vocoder.
