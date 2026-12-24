# Design

## Choices

**Agents dial out over one WebSocket.** Nothing listens on the router or the PC, and there is no broker to run, secure and update. The connection is pinged from both ends, because after a failover a dead one looks alive for many minutes.

**State and events are treated differently.** State (load, links, devices) is sent when it changes and again after every connect: losing some is harmless. Events and command results are kept, in order, until the control plane says it has stored them. Session and sequence number identify each, so a repeat is stored once. An agent keeps 1000 in memory; they don't survive a restart of the agent.

**A command runs at most once.** A lost answer leaves it marked "no answer; it may have run", and nobody tries again on their own. To an offline agent nothing is queued, so a shutdown can't arrive the next morning. For the same reason a schedule skips a run that is over two minutes late. The one exception is the end of a timed route, which is always right to do.

**A goodbye tells sleep from trouble.** An agent says why it is leaving. A PC that sleeps, or one that some other agent can wake, is never an alert.

**The routing helper is a control loop.** `mwan3 restart` drops rules it doesn't know. The helper compares what should exist with what does, once when something changes and every 10 s, and fixes the difference. Its rules have priority 1500: after Tailscale's (1310 to 1370) and before mwan3's (2001 on). Only devices with a DHCP reservation can be routed, because a rule follows the address. Choices are in RAM: a reboot returns everything to automatic.

**Traffic is counted by the control plane** from the router's plain counters, so the router needs no database. A counter that went down means a reboot. Traffic between the last report and a reboot is not counted.

**mwan3 only knows up and down.** Loss and latency come from its own tracking pings over the last minute. A link gets "bad" at 5 % loss or 300 ms and good again below 2 % and 200 ms, so it doesn't flap.

**Every secret is made by the program**, with 128 random bits or more. That makes a plain hash enough to store them, and there is nothing to gain from guessing passwords.

## What an attacker gets

| Takes over | Can | Can't |
| --- | --- | --- |
| an agent's token | report nonsense as that machine; receive the commands meant for it | see or command other machines |
| the agent on the router | that, plus wake machines and move reserved devices between the house's own links | become root through the helper: it takes three requests and checks every field |
| the agent on the PC | that, plus turn the PC off, if polkit allows it | |
| a viewer's login | see everything, devices on the LAN included | change anything |
| an admin's login, or the control plane | run any command that agents offer | run anything else: agents have a fixed list, decided by the configuration on each machine |

The page has a strict Content-Security-Policy and shows names from the LAN only as text. Requests from other sites are refused.

## Adding a module

One file in `internal/modules` with `Name`, `Every` and `Poll`, and `Commands` if it does things; a section in `config.go`. State arrives in the page under the module's name without the control plane knowing about it. To make alerts or charts of it, add it to `conditions` and `measure` in `internal/server/watch.go`; to show it, to `web/app.js`.
