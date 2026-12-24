# warden

Read [README.md](README.md), then [docs/design.md](docs/design.md): it says why, and what must stay true.

- `./check.sh` before every commit. New behaviour comes with a test; what crosses the network is tested in `internal/demo`, with the real agents and control plane in a made-up home. What a person does on the page is tested in `web/e2e`.
- Look at the page after any change to `web/`: light, dark, and a phone's width. `go run ./cmd/warden-demo` in one terminal and `npm run dev` in `web/` in another show it as you edit.
- No new dependency for what a few lines do. The page is Svelte 5 (runes), Vite and TypeScript, and nothing it needs at run time comes from anywhere else. Its CSP allows no inline style or script, so no `style=` and no `--x` passed to a component.
- The agent runs on a router with 256 MB of memory: when a file says the same, read it and don't run a program.
- Examples use documentation addresses (192.0.2.0/24, example.net). No real address, MAC, name or secret in this repository.
- The helper is root. A new request there needs a reason in the commit message.
