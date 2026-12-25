# warden

Watches a home and does things in it: internet links, devices, the PC, the UPS. An **agent** runs on each machine and a **control plane** shows them all on one page, remembers what happened, tells you when something is wrong and passes on commands.

![The page: what is fine, what is not, and what happened lately](docs/page.png)

Try it on your computer, with a made-up home and nothing to set up:

    npm --prefix web ci && npm --prefix web run build
    go run ./cmd/warden-demo

## What it does

- **Links**: which of mwan3's internet links is up, in use, slow or losing packets; traffic now, per day and against a monthly cap, with where it is heading.
- **Routing**: put one device on one link, for good or for an hour. If that link goes down or bad, the device moves off it and comes back by itself.
- **Machines**: load, memory, disks, temperatures and UPS; sleep, restart, shut down and Wake-on-LAN, now or on a schedule.
- **Alerts**: sent when something has been wrong for a while, when it gets worse and when it is over, through [ntfy](https://ntfy.sh) or a webhook. A PC that may be put to sleep is no alert when it is off.
- **A record**: every event, and every command with who gave it and what came of it.

There is a [JSON API](docs/api.md) for scripts and `/metrics` for Prometheus.

## How it fits together

    router: warden ──┐                       ┌── browser
        warden helper│ (root, routes only)   │
                     ├── HTTPS ──> wardend ──┤
    PC:     warden ──┘             SQLite    └── ntfy, webhook

Agents dial out over one WebSocket, so nothing listens on the router or the PC. Each binary is a single file. [docs/design.md](docs/design.md) says why things are the way they are, and what an attacker gets from each part.

## Set it up

1. The control plane, on a machine that is always on: [docs/wardend.md](docs/wardend.md).
2. Agents: [docs/openwrt.md](docs/openwrt.md) for a router, [docs/linux.md](docs/linux.md) for a PC.

## Work on it

`./check.sh` runs the checks; CI adds the container build, shellcheck and a search for secrets. It needs Go, Node 26, a C compiler (for Go's race detector) and a Chromium for the browser tests: `npx --prefix web playwright install chromium` gets one. `./build.sh` puts the binaries in `dist/`; Vite builds the page and Go puts it into `wardend`.

| | |
| --- | --- |
| `cmd/` | `warden` (agent and router helper), `wardend` (control plane), `warden-demo` |
| `internal/wire` | what agents and control plane say to each other |
| `internal/agent` | polling, the connection, keeping events until they are stored |
| `internal/modules` | everything an agent can watch and do |
| `internal/router` | the root helper |
| `internal/server` | the control plane |
| `internal/demo` | the made-up home, also the end-to-end tests |
| `web/` | the page: Svelte 5, Vite, TypeScript; `e2e/` drives it in a browser |
| `deploy/` | service files and example configurations |
