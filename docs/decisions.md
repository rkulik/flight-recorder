# Decisions

What was chosen, what was rejected and why.

## Go instead of TypeScript

**Choice**: Go for both commands.
**Why**: A single file to install, low memory use, and good access to kernel and systemd events.
**Rejected**: TypeScript on Node.js. It needs a runtime on every server and a native or polling-based way to get network events.

## Separate recorder and MCP server

**Choice**: Two processes that share only the database.
**Why**: The recorder runs all the time under its own user. The MCP server lives only as long as the agent's session and cannot write.
**Rejected**: One service that does both. It would need an open port or a socket, and its own login.

## Store changes only, no snapshots

**Choice**: One row per change. A state is worked out from the newest row per subject.
**Why**: Both tools read the same rows, so they cannot contradict each other, and a quiet server writes little to its SD card.
**Rejected**: A full snapshot every minute. It misses a route that is gone for two seconds and stores the same data again and again.

## Sessions as the only record of gaps

**Choice**: The recorder updates `last seen` with every measurement. When it loses events, cannot write, or notices a clock jump, it ends the session and starts a new one with a full comparison.
**Why**: A restart, a power cut, lost events and a full disk are all handled in the same way.
**Rejected**: Writing a gap entry when something goes wrong. After a power cut or on a full disk, nobody can write it.

## Rollback journal instead of WAL

**Choice**: SQLite's default rollback journal, with a short waiting time when the file is locked.
**Why**: In WAL mode, a reader normally needs write access to a shared file next to the database. That would break the strict read-only access of the MCP server.
**Rejected**: WAL. Its advantage, reading while writing, hardly matters with one small write every 30 seconds.

## Run `journalctl` instead of reading the log files

**Choice**: Start `journalctl` with a fixed list of arguments and JSON output, without a shell. Match the search text in Go.
**Why**: No cgo, and nothing the agent sends can turn into an option or a pattern for `journalctl`.
**Rejected**: The systemd log library, which needs cgo and with it a separate build environment per platform.

## Logs only for allowed services

**Choice**: `log_services` in the settings is empty at first. `kernel` can be allowed like a service. Known secret formats are hidden before the length limit is applied.
**Why**: Hiding secrets cannot be complete, so the owner decides what an agent may read at all.
**Rejected**: All services by default. Easier to start with, but it would hand every log to an AI provider without asking.

## A dedicated SSH key that can only start the MCP server

**Choice**: The install guide recommends a separate SSH key that is limited to `flight-recorder mcp` on the server.
**Why**: With a normal key, an agent that can run commands on the laptop could log in to the server and bypass the read-only tools.
**Rejected**: Recommending the owner's normal key. It works, but makes the read-only access depend on the agent's good behaviour. The guide mentions this risk.

## Only real changes of neighbours

**Choice**: Record a neighbouring device when it is first seen and when its hardware address changes. Ignore the kernel's own bookkeeping, such as reachable or stale.
**Why**: A changed hardware address is a sign of an address conflict. The bookkeeping changes all the time and would bury everything else.
**Rejected**: Recording every event.

## Debian packages

**Choice**: GoReleaser builds `.deb` packages and plain binaries. The package creates the `flight-recorder` user, installs the unit and starts the service.
**Why**: One command to install and one to remove on both supported systems.
**Rejected**: An install script piped into a shell, which is a poor fit for a project about safe access.

## Leave out short successful jobs

**Choice**: A job, meaning a service started by a timer or one that does its work while starting, is not recorded if it succeeds in less than 5 seconds. Failures always are.
**Why**: Timers start small jobs every few minutes. Two entries for each run would bury the changes that matter.
**Rejected**: Recording every step of every service.

## End the session when the clock jumps

**Choice**: A clock jump is recorded as a change and begins a new session.
**Why**: Within a session, times then always go forward, so "the state at 17:40" has one meaning. The time that was skipped shows up as a gap, which is what it is.
**Rejected**: Correcting the times of earlier records. It is a guess, and wrong if the clock was right before.

## Compare the search text after hiding secrets

**Choice**: `search_logs` first hides secrets and then looks for the text.
**Why**: Otherwise a search for the first letters of a password would tell whether they are right.
**Rejected**: Searching the original line, although it finds more.

## Keep recording if one area cannot be

**Choice**: If a source cannot start, for example because systemd does not answer, the others go on. The area is reported as a problem until it is recorded again.
**Why**: The network matters most when other parts of the server are broken.
**Rejected**: Treating it like lost events, which would end the session for all areas again and again.
