# Design

## Choices

**Agents dial out over one WebSocket.** Nothing listens on the router or the PC, and there is no broker to run, secure and update. The connection is pinged from both ends, because after a failover a dead one looks alive for many minutes.

**State and events are treated differently.** State (load, links, devices) is sent when it changes and again after every connect: losing some is harmless. Events and command results are kept, in order, until the control plane says it has stored them. Session and sequence number identify each, so a repeat is stored once. An agent keeps 1000 in memory; they don't survive a restart of the agent.

**A command runs at most once.** A lost answer leaves it marked "no answer; it may have run", and nobody tries again on their own. To an offline agent nothing is queued, so a shutdown can't arrive the next morning. For the same reason a schedule skips a run that is over two minutes late. The one exception is the end of a timed route, which is always right to do.

**A goodbye tells sleep from trouble.** An agent says why it is leaving. A machine that offers sleep, which is what `power` without `always_on` does, may be off any time: its silence is never an alert.

**The routing helper is a control loop.** `mwan3 restart` drops rules it doesn't know. The helper compares what should exist with what does, once when something changes and every 10 s, and fixes the difference. Its rules have priority 1500: before mwan3's (2001 on) and after Tailscale's (1310 to 1370), which Tailscale only puts there if mwan3's rules exist when it starts; else they are at 5210 to 5270 and a moved device can't reach the tailnet until `tailscaled` is restarted. A moved device looks only at its link's table, so it can't open the modem page of another link. Only devices with a DHCP reservation can be routed, because a rule follows the address. Choices are in RAM: a reboot returns everything to automatic.

**Traffic is counted by the control plane** from the router's plain counters, so the router needs no database. A counter that went down means a reboot. Traffic between the last report and a reboot is not counted. What went by while `wardend` was off counts for the day it is back, so on the day a billing month begins it can land in the wrong one.

**mwan3 only knows up and down.** Loss and latency come from its own tracking pings over the last three minutes. A link gets "bad" at 5 % loss, of at least three pings, or 300 ms, and good again after a minute at 2 % and 200 ms or better. That way 1 % loss rarely counts and 6 % nearly always does, without much back and forth. A ping target that is dead while another answers doesn't count against the link.

**Every token and password for `wardend` is made by it**, with 128 random bits or more. That makes a plain hash enough to store them, and there is nothing to gain from guessing passwords.

## What an attacker gets

| Takes over | Can | Can't |
| --- | --- | --- |
| an agent's token | report nonsense as that machine, a list of machines it claims to wake included, so that the page's Wake button may go to it; receive the commands meant for it; send you up to about 120 false alerts a day | see or command other machines, or keep their alerts from you |
| the agent on the router | that, plus wake machines and move reserved devices between the house's own links | become root through the helper: it takes three requests, and runs `ip` and `conntrack` only with an address of the LAN and a table of mwan3 |
| a backup or the database file | see everything recorded, devices included | log in or act as an agent: it holds only hashes |
| the agent on the PC | that, plus turn the PC off, if polkit allows it | |
| a viewer's login | see everything, devices on the LAN included | change anything |
| an admin's login, or the control plane | run any command that agents offer, make and replace agents' tokens, remove agents with their measurements | run anything else: agents have a fixed list, decided by the configuration on each machine |

The page has a strict Content-Security-Policy and shows names from the LAN only as text. Requests from other sites that would change something are refused.

## Adding a module

A type in `internal/modules` with `Name`, `Every` and `Poll`, and `Commands` if it does things; a section in `config.go`; and what it reports as a type in `internal/wire/state.go`, because the control plane takes nothing it doesn't know. To make alerts or charts of it, add it to `conditions`, `source` (so that an alert stays while the module can't be read) and `measure` in `internal/server`; to show it, to `web/src`.
