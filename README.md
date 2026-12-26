# Flight Recorder

Flight Recorder keeps a record of what changes on a Linux server and lets an AI agent read it, so that you can find out why something broke, even after the fault is gone.

## The outage behind it

One evening my home server was unreachable, although it was running. The route to its own network had disappeared, most likely because another device had claimed the server's address. Faults like this are hard to explain afterwards:

- **The evidence disappears.** A restart brought the route back, and with it went the only proof that it had been missing.
- **Logs only tell part of the story.** Nothing logs that a route is *missing*.
- **Getting help from an agent is risky.** An agent that can run commands on a server can also break it.

Flight Recorder writes down every change as it happens. An agent can look at it afterwards, and it can do nothing but look.

You can replay that outage with made-up addresses, without installing anything on a server. You need `make`, Docker and an agent that supports MCP:

```sh
make replay
```

Add this entry to the MCP settings of your agent:

```json
{
  "mcpServers": {
    "outage": {
      "command": "docker",
      "args": ["run", "-i", "--rm", "flight-recorder-replay"]
    }
  }
}
```

Then ask it: *“My server was unreachable around 17:45 on 10 March 2026. What happened?”*

This is part of what the agent gets to see when it asks for the state at 17:50:

```json
"problems": [
  {
    "problem": "there is no default route, so nothing outside the server's own networks can be reached",
    "area": "network",
    "since": "2026-03-10T17:44:52.000+01:00"
  },
  {
    "problem": "the server has the address 192.0.2.10/24 on eth0, but its own network 192.0.2.0/24 has no route, so devices there cannot reach the server",
    "area": "network",
    "subject": "address 192.0.2.10/24 dev eth0",
    "since": "2026-03-10T17:44:52.000+01:00"
  }
]
```

## What it records

| Area | What | How |
| --- | --- | --- |
| Network | routes, addresses, links, neighbouring devices | as it happens |
| Services | systemd services that start, stop, fail or restart | as it happens |
| System | starts of the server, whether it was shut down properly, clock jumps | as it happens |
| Resources | processor, memory, disks, temperature, and when a value is above its limit | every 30 seconds |
| Connectivity | whether the router answers and names can be looked up | every 30 seconds |

If nothing was recorded for a while, the agent is told about that gap, so it does not mistake it for a quiet time. Successful runs of timers and other jobs that take less than 5 seconds are left out, because they would bury everything else.

## What an agent can do

| Tool | Answer |
| --- | --- |
| `get_system_state` | what the server looks like now or looked like earlier, problems first |
| `list_system_changes` | what changed in a period, in order, with gaps |
| `search_logs` | log lines of the services you have allowed |

There is no fourth one. It cannot run commands or change anything. The [threat model](docs/threat-model.md) says what that protects against and what it does not, including secrets and planted instructions in logs.

## Install

On Debian 12 or 13 or Raspberry Pi OS:

```sh
file=flight-recorder_$(dpkg --print-architecture).deb
wget "https://github.com/rkulik/flight-recorder/releases/latest/download/$file"
sudo apt install "./$file"
```

Then connect your agent over SSH with a key that can only read the recording. The [install guide](docs/install.md) takes you there in less than ten minutes.

## How it works

```
server                                               laptop
┌──────────────────────────────────────────┐        ┌─────────┐
│ kernel, systemd ──► flight-recorder      │        │         │
│                     record               │        │         │
│                        │ writes          │        │         │
│                        ▼                 │        │         │
│                     recording.db         │  SSH   │         │
│                        │ only reads      │◄──────►│  agent  │
│                        ▼                 │        │         │
│ journalctl ───────► flight-recorder mcp  │        │         │
└──────────────────────────────────────────┘        └─────────┘
```

One Go program with two commands that share nothing but a SQLite file. `record` runs all the time as a service without administrator rights. `mcp` only runs while an agent is connected, and it opens the file read-only. Neither opens a port.

- [Decisions](docs/decisions.md): what was chosen, what was rejected and why
- [Comparison](docs/comparison.md) with similar projects

## Development

```sh
make test             # recorder and tools with scripted observations and a scripted clock
make test-container   # the same against a real network and systemd in Debian containers
make lint
```

## License

Distributed under the [MIT License](https://github.com/rkulik/flight-recorder/blob/main/LICENSE), Copyright © 2026-PRESENT [René Kulik](https://www.kulik.io/)
