# The control plane

`wardend` is one file and one SQLite database. It speaks HTTPS itself, or plain HTTP to a reverse proxy.

Set your time zone (`TZ`) in `deploy/wardend/wardend.container` first. The same lines install a new version:

    podman build -t wardend --build-arg VERSION=$(git describe --tags --always) .
    install -D -m 0644 -t ~/.config/containers/systemd deploy/wardend/wardend.container
    systemctl --user daemon-reload && systemctl --user restart wardend
    loginctl enable-linger   # else it stops when you log out

The first start can take a minute and a half, while Podman waits for the network to be declared up. Give each build its own `VERSION`: an open page reloads itself when it changes.

Without a container, `./build.sh` puts `wardend-linux-*` in `dist/`; run it with a unit of your own.

Make yourself a login. The password is printed once:

    podman exec systemd-wardend /wardend user add ann

Everything else is in `wardend -h`: users, agents, backup, and the environment variables that configure it.

**TLS.** Agents refuse plain HTTP to another machine, and the login cookie needs HTTPS. Either put `wardend` behind a proxy that has a certificate, or set `WARDEND_TLS_CERT` and `WARDEND_TLS_KEY`; it notices when they are renewed. A proxy must pass WebSockets on `/agent` and not buffer `/api/stream`. In Caddy, `reverse_proxy 127.0.0.1:8080` does both. The container file is for such a proxy. To have the container speak HTTPS itself, publish its port on more than 127.0.0.1, take `WARDEND_BEHIND_PROXY` out, and mount the directory with certificate and key so that user 65532 can read them. If the certificate is not from a public authority, name the authority's on each agent: `"ca_file": "/etc/warden/ca.pem"`.

**Time.** Billing months and schedules follow `TZ`, a name such as `Asia/Kolkata`. After changing it, or anything else in `deploy/wardend/wardend.container`, run the `install` and `daemon-reload` lines above again: Podman reads the installed copy.

**Alerts.** `WARDEND_NTFY` is a topic's address. Anyone who knows a topic on ntfy.sh can read it, so choose a long random name. An agent can have about 20 messages sent at once and then 4 an hour, by ntfy and by webhook alike; the last few are kept for critical alerts, and the page always shows them all. To see that it works, stop the router's agent: ten minutes later you should hear of it. If messages stop getting through, the page says so. If the database can't be written, `wardend` says so by ntfy and webhook, and `/healthz` answers 503.

**Updating.** Agents and `wardend` may be updated in any order: each ignores what it doesn't know. An older `wardend` refuses a newer one's database, so make a backup first.

**Backup.** `wardend backup <file>` copies the database while it runs. The file lists every device on the LAN: keep it private. In the container, write it to `/data` and copy it out:

    podman exec systemd-wardend /wardend backup /data/copy.db
    podman cp systemd-wardend:/data/copy.db . && podman unshare rm "$(podman volume inspect wardend -f '{{.Mountpoint}}')/copy.db"

To restore, put the copy in place of `wardend.db`, without the old `-wal` and `-shm` files next to it. Write over the file rather than replacing it: it has to go on belonging to the container's user.

    systemctl --user stop wardend
    podman unshare sh -c 'cd "$1" && cat > wardend.db && rm -f wardend.db-wal wardend.db-shm' sh "$(podman volume inspect wardend -f '{{.Mountpoint}}')" < copy.db
    systemctl --user start wardend

It keeps readings by the minute for a month, by the hour for 400 days, and events and commands for 400 days, of events the last 20,000 of each agent. Bytes per link and day are kept for good: three links make a thousand small rows a year.
