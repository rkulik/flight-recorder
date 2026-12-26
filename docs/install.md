# Install guide

This takes less than ten minutes. You need a server with Debian 12 or 13 or Raspberry Pi OS (Bookworm or newer), on a Raspberry Pi 2 or newer, a 64-bit ARM machine or a 64-bit PC, and an SSH login to it.

Commands marked **server** run on the server, commands marked **laptop** on the computer your agent runs on. Replace `you@server` with your own login.

## 1. Install the recorder

**Server:**

```sh
file=flight-recorder_$(dpkg --print-architecture).deb
wget "https://github.com/rkulik/flight-recorder/releases/latest/download/$file"
sudo apt install "./$file"
```

The recorder starts right away and after every start of the server. It runs under its own user without administrator rights, and it does not open a port. Check it with `systemctl status flight-recorder`.

## 2. Create a key that can only read the recording

An agent that can run commands on your laptop could use your normal SSH key to log in to the server and do anything you can do. Give it a key of its own that can start nothing but Flight Recorder's read-only side.

**Laptop:**

```sh
ssh-keygen -t ed25519 -N "" -C flight-recorder -f ~/.ssh/flight-recorder
{ printf 'restrict,command="/usr/bin/flight-recorder mcp" '; cat ~/.ssh/flight-recorder.pub; } |
  ssh you@server 'mkdir -p -m 700 ~/.ssh && cat >> ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys'
```

Some desktops, such as GNOME, offer every key in `~/.ssh` on every connection. The server would then start Flight Recorder instead of your normal login, and `scp` would fail with `Connection closed`. This prevents it. If you log in with a key of your own, add its path as an `IdentityFile` line, too:

```sh
printf '\nHost server\n  IdentitiesOnly yes\n' >> ~/.ssh/config
```

The separate key only helps if the agent cannot use your normal key as well. Protect that one with a passphrase, and do not let the agent run `ssh` without asking you.

## 3. Connect your agent

**Laptop:** add this entry to the MCP settings of your agent:

```json
{
  "mcpServers": {
    "flight-recorder": {
      "command": "ssh",
      "args": ["-i", "/home/you/.ssh/flight-recorder", "-o", "IdentitiesOnly=yes", "-T", "you@server"]
    }
  }
}
```

Now ask your agent: *“What does my server look like right now? Is anything wrong?”*

## 4. Optional: let the agent read logs

No log can be read until you allow it. Whatever the allowed services log may be sent to the provider of your agent. Passwords and keys in known formats are hidden, but not every secret can be recognised, so choose services that do not log any. More on this in the [threat model](threat-model.md).

**Server:** name the services in `/etc/flight-recorder/config.toml`:

```toml
log_services = ["ssh", "NetworkManager", "kernel"]
```

The user you log in with must be allowed to read the system log. This takes effect with the next login:

```sh
sudo usermod -aG systemd-journal "$USER"
```

### Keep the logs across restarts

Recent versions of Raspberry Pi OS keep the logs in memory only, so a restart deletes them, and with them the reason for a fault. Check it:

```sh
ls -d /var/log/journal/*
```

If this finds nothing, switch it on:

```sh
sudo mkdir -p /etc/systemd/journald.conf.d /var/log/journal
printf '[Journal]\nStorage=persistent\n' | sudo tee /etc/systemd/journald.conf.d/90-persistent.conf
sudo systemctl restart systemd-journald
```

This writes more to an SD card. `SystemMaxUse=200M` in the same file limits the space.

## Settings

Everything else has a default that suits a small home server. All settings are explained in `/etc/flight-recorder/config.toml`. After a change, run `sudo systemctl restart flight-recorder`.

## Update and remove

To update, repeat step 1. Your settings and records are kept.

```sh
sudo apt remove flight-recorder   # keeps settings and records
sudo apt purge flight-recorder    # deletes them, too
```

On the server, also remove the line that ends in `flight-recorder` from `~/.ssh/authorized_keys`.

## If it does not work

| What you see | What to do |
| --- | --- |
| The agent cannot connect | Run the `ssh` command from step 3 yourself. It should wait silently for input. End it with Ctrl+C. |
| Your normal `ssh` hangs, or `scp` says `Connection closed` | The new key is used for them. Add the lines for `~/.ssh/config` from step 2. |
| `nothing has been recorded yet` | The recorder has not run. See `systemctl status flight-recorder` and `journalctl -u flight-recorder`. |
| `an unknown setting` | There is a typo in `/etc/flight-recorder/config.toml`. The message names it. |
| The router shows `check unavailable` | Your router has never answered a ping or a connection. This is not a problem. |
