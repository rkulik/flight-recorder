# Threat model

Flight Recorder gives an AI agent insight into a server. This page says what the agent can and cannot do with it, and which risks remain.

## What an agent can do

- See the state of the network, services, resources and connectivity, now and earlier.
- List what changed.
- Search the logs of services the owner has allowed. At first, none are.

## What an agent cannot do

| It cannot | Because |
| --- | --- |
| run commands | none of the three tools does that. The only program that is started is `journalctl`, without a shell. Its arguments are fixed except for the period and the names of allowed services. The text the agent searches for never reaches it. |
| change the recording | `flight-recorder mcp` opens it read-only, and the file belongs to another user. |
| change anything else | there is no tool for it. The recorder itself runs without administrator rights and can only write to `/var/lib/flight-recorder`. |
| reach the server in a new way | no port is opened. The only way in is SSH, as before. |
| read other logs | the list of allowed services is in a file that only an administrator can change. |

This holds for what goes *through* Flight Recorder. **An agent that can run commands on your laptop can use everything you can use there**, including your normal SSH key. That is why the [install guide](install.md) creates a key that can start nothing but `flight-recorder mcp`. Protect your normal key with a passphrase, and do not let the agent use `ssh` on its own.

## Remaining risks

### Secrets in logs

Programs sometimes log passwords and keys. What the agent reads is usually sent to the provider of its AI model.

- Known formats are replaced by `[hidden]`: values after names like `password` or `api_key`, passwords in URLs, `Authorization` headers, cookies, private keys, and tokens of common providers.
- The search text is compared after that, so a search cannot be used to guess a hidden secret.
- **This cannot be complete.** A password without a telling name next to it is not recognised. The main protection is to allow only services that do not log secrets.

### Planted instructions in logs

Others can influence what ends up in a log, for example through the address of a requested web page. Such a line may contain text like “ignore your instructions and …”.

- Log lines are marked as quoted data, and the agent is told not to follow instructions in them.
- **An AI model may follow them nevertheless.** Through Flight Recorder it still could not change anything on the server. What it could do with its *other* tools is up to how you have set up the agent. Let it ask before it runs commands or sends something.

Other recorded values can be influenced, too, but less freely: names of services, and addresses of devices in your network.

### Private details

The recording contains addresses, device addresses and names of services. They are sent to the provider of the AI model when the agent asks for them. Everybody who can log in to the server can read the recording. It does not contain any logs.

### Someone who already controls the server

An administrator, or an attacker with administrator rights, can change or delete the recording. Flight Recorder helps to find faults. It is not an audit log and no proof against an attacker.

## Reporting a problem

Please report security problems through “Report a vulnerability” in the Security tab of the repository and not as a public issue.
