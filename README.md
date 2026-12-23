# ambe-server

Codes and decodes digital voice for programs on your network. It works as an ordinary AMBEserver: it puts a DVSI AMBE-3000 or AMBE-3003 vocoder chip on a USB stick or serial board (ThumbDV, DV3000U, DVstick 33) on the network over UDP, one datagram for each of the chip's own packets.

Beyond that, it has:

- **a control panel** in the web browser, with the settings and what every encoder is doing,
- **a software vocoder** for DMR, YSF and NXDN, installed with one click, for when there is no stick,
- **several encoders at once**, sticks and software vocoders in any mix, on one UDP port or on several.

It is a single program written in Go, with a systemd service, for Debian 12 and 13 and Raspberry Pi OS (arm64, amd64, armhf).

## Install

```bash
curl -fsSL https://w1jar.github.io/ambe-server/install.sh | sudo sh
```

More, including a setup without the script, is on the [install page](https://w1jar.github.io/ambe-server/).

## Use

Plug the stick in. The server finds it, and listens on UDP port 2460. In the program that needs the vocoder, enter the address of this computer and that port.

The control panel is at `http://<address of this computer>:2460`.

**There is no password**, neither for the panel nor for the encoders. Anyone who can reach them can use them and change the settings. Keep the server inside your own network.

### Encoders

An encoder is one stick or one software vocoder, and serves one client at a time. Add as many as you need in the panel, up to 16.

A stick with three channels, the DVstick 33, serves three clients at once. The server sees that by itself and shows the channels as three encoders. They share the UDP port, or get three ports in a row (a setting that appears once the stick works). To a client, each is a stick of its own: a client that resets its chip does not disturb the other two.

- Encoders with the **same UDP port** share its clients: each new client gets the first encoder that is free, in the order of the list.
- An encoder with **a port of its own** is chosen by the port, for example a stick for D-Star next to software vocoders for DMR.
- When all are taken, others wait until a client has been quiet for the time in the settings (10 seconds). A client that restarts gets its encoder back at once if it begins with a reset, as nodespot does.

"Find the stick" uses the first free USB stick that looks like an AMBE stick. Choose the serial port yourself for a board on other ports, or to tell two sticks apart. Sticks run at 460800, 230400 or, with three channels, 921600 baud; the server finds out which, within about ten seconds.

### Software vocoder

The panel installs [md380-emu](http://dvswitch.org/), from the package repository of DVSwitch, on arm64 and amd64. Each software vocoder is a process of its own that cannot be reached from the network.

It works at the rate of DMR, YSF and NXDN, with and without error correction. It cannot do D-Star. A client that asks for that is told no, and the panel shows it.

### Settings outside the panel

These are in `/etc/default/ambe-server`. After a change, run `sudo systemctl restart ambe-server`.

| Setting | Option | Default | Meaning |
| --- | --- | --- | --- |
| `PANEL` | `-panel` | `:2460` | TCP address of the control panel. `127.0.0.1:2460` lets in only a browser on the same computer; empty turns the panel off. |
| `PANEL_HOSTS` | `-panel-hosts` | | Names to open the panel by, separated by commas. Addresses and names of a local network (`name`, `name.local`, `name.lan`) always work. |
| `BIND` | `-bind` | | IP address the encoders listen on. Empty is all of them. |

The settings of the panel are in `/var/lib/ambe-server/settings.json`. The log is in the panel and in `journalctl -u ambe-server`.

## Good to know

- **A new client finds the chip just reset**, with parity fields off, and has to set its rate. So does a client that comes back after somebody else used the chip, or after the stick was unplugged. Audio that is only noise is the sign of a client that did not set the rate again: restart it.
- **Sticks may come and go.** The server opens a stick again when it is back, and resets a chip that has stopped answering.

## Build

Go 1.25 or later.

```bash
make build
```

```bash
make test
```

`make debs` builds the packages for all three architectures into `dist/`.

`bin/ambe-server` also runs without the package, with its settings in `ambe-server.json` in the current directory. The panel then cannot install the software vocoder, but uses one in `/opt/md380-emu` (option `-md380`). Run that way, md380-emu can be reached from the network, on a random UDP port.

## License

[GPL-3.0](LICENSE). This program contains no vocoder: it uses your AMBE-3000 chip, or md380-emu, which comes from DVSwitch and not from here.
