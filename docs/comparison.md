# Comparison

Other tools cover parts of this, and some of them do much more. As of December 2026, based on their documentation:

| | Keeps the past | Network state | For agents | Good choice if you |
| --- | --- | --- | --- | --- |
| **Flight Recorder** | yes, 30 days | every change, as before and after | yes, read-only over SSH | run one or a few servers and want to know why something broke |
| [linux-mcp-server](https://github.com/rhel-lightspeed/linux-mcp-server) | no record of its own | current | yes, read-only tools, also over SSH; running scripts is an optional experiment | want an agent to look at a live system, especially with Red Hat's distributions |
| [Netdata](https://learn.netdata.cloud/docs/netdata-ai/mcp) | yes, metrics and alerts | metrics and current connections | yes, through its own port or its cloud | want dashboards, alerts and metrics for many servers |
| [rtmon](https://man7.org/linux/man-pages/man8/rtmon.8.html) with `ip monitor` | yes, until you delete the file | every change | no | only need the network and are happy to read it yourself |
| An agent with a shell over SSH | no | current | yes, with all the risks | trust the agent with the server |

## What makes the difference

- **linux-mcp-server** offers more to look at than Flight Recorder: processes, storage and log files, for example. Apart from the logs, it looks at the present, though. A route that was gone for two seconds, or before the last restart, is no longer there to be found. The two go well together.
- **Netdata** is a complete monitoring system and far better at metrics. Flight Recorder records what something *was*, such as a route and its gateway, and not only how much of it there was.
- **rtmon** is part of `iproute2` and records the same network events. It does not cover services or resources, and it has no way to ask for the state at a certain time.

Flight Recorder has no web interface, no alerts and no support for many servers in one place. If you need those, use a monitoring system.
