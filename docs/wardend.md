# The control plane

`wardend` is one file and one SQLite database. It speaks HTTPS itself, or plain HTTP to a reverse proxy.

    podman build -t wardend .
    cp deploy/wardend/wardend.container ~/.config/containers/systemd/
    systemctl --user daemon-reload && systemctl --user start wardend

Without a container, `./build.sh` puts `wardend-linux-*` in `dist/`; run it with a unit of your own.

Make yourself a login. The password is printed once:

    podman exec systemd-wardend /wardend user add ann

Everything else is in `wardend -h`: users, agents, backup, and the environment variables that configure it.

**TLS.** Agents refuse plain HTTP to another machine, and the login cookie needs HTTPS. Either put `wardend` behind a proxy that has a certificate, or set `WARDEND_TLS_CERT` and `WARDEND_TLS_KEY`; it notices when they are renewed. A proxy must pass WebSockets on `/agent` and not buffer `/api/stream`. In Caddy, `reverse_proxy 127.0.0.1:8080` does both.

**Time.** Set `TZ`: billing months and schedules follow it.

**Alerts.** `WARDEND_NTFY` is a topic's address. Anyone who knows a topic on ntfy.sh can read it, so choose a long random name.

**Backup.** `wardend backup <file>` copies the database while it runs. The file lists every device on the LAN: keep it private.

It keeps readings by the minute for a month, by the hour for 400 days, and events and commands for 400 days.
