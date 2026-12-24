# warden

Read [README.md](README.md), then [docs/design.md](docs/design.md): it says why, and what must stay true.

- `./check.sh` before every commit. New behaviour comes with a test; what crosses the network is tested in `internal/demo`, against the real programs.
- `go run ./cmd/warden-demo` and look, after any change to `web/`: light, dark, and a phone's width.
- No new dependency for what a few lines do. The page has none, and no build step.
- The agent runs on a router with 256 MB of memory: don't run programs in a loop when a file says the same.
- Examples use documentation addresses (192.0.2.0/24, example.net). No real address, MAC, name or secret in this repository.
- The helper is root. A new request there needs a reason in the commit message.
