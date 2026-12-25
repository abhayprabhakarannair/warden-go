# The control plane

`wardend` is one file and one SQLite database. It speaks HTTPS itself, or plain HTTP to a reverse proxy.

    podman build -t wardend --build-arg VERSION=$(git describe --tags --always) .
    install -D -m 0644 -t ~/.config/containers/systemd deploy/wardend/wardend.container
    systemctl --user daemon-reload && systemctl --user start wardend
    loginctl enable-linger   # else it stops when you log out

Give each build its own `VERSION`: an open page reloads itself when it changes.

Without a container, `./build.sh` puts `wardend-linux-*` in `dist/`; run it with a unit of your own.

Make yourself a login. The password is printed once:

    podman exec systemd-wardend /wardend user add ann

Everything else is in `wardend -h`: users, agents, backup, and the environment variables that configure it.

**TLS.** Agents refuse plain HTTP to another machine, and the login cookie needs HTTPS. Either put `wardend` behind a proxy that has a certificate, or set `WARDEND_TLS_CERT` and `WARDEND_TLS_KEY`; it notices when they are renewed. A proxy must pass WebSockets on `/agent` and not buffer `/api/stream`. In Caddy, `reverse_proxy 127.0.0.1:8080` does both.

**Time.** Set `TZ`: billing months and schedules follow it.

**Alerts.** `WARDEND_NTFY` is a topic's address. Anyone who knows a topic on ntfy.sh can read it, so choose a long random name. An agent can have about 20 messages sent at once and then 4 an hour, by ntfy and by webhook alike; the last few are kept for critical alerts, and the page always shows them all.

**Backup.** `wardend backup <file>` copies the database while it runs. The file lists every device on the LAN: keep it private. In the container, write it to `/data` and copy it out:

    podman exec systemd-wardend /wardend backup /data/copy.db
    podman cp systemd-wardend:/data/copy.db . && podman unshare rm "$(podman volume inspect wardend -f '{{.Mountpoint}}')/copy.db"

To restore, put the copy in place of `wardend.db`, without the old `-wal` and `-shm` files next to it. Write over the file rather than replacing it: it has to go on belonging to the container's user.

    systemctl --user stop wardend
    podman unshare sh -c 'cd "$1" && cat > wardend.db && rm -f wardend.db-wal wardend.db-shm' sh "$(podman volume inspect wardend -f '{{.Mountpoint}}')" < copy.db
    systemctl --user start wardend

It keeps readings by the minute for a month, by the hour for 400 days, and events and commands for 400 days, of events the last 20,000 of each agent. Bytes per link and day are kept for good: three links make a thousand small rows a year.
