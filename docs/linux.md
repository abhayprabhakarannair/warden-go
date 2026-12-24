# An agent on a Linux PC

1. In the page, under Access, add an agent. If the router can wake this PC, use the same name in both places, and they show as one.
2. Install:

       sudo useradd --system --shell /usr/sbin/nologin warden
       sudo install -m 0755 dist/warden-linux-amd64 /usr/local/bin/warden
       sudo install -D -m 0644 deploy/linux/warden.json /etc/warden/warden.json
       sudo install -m 0640 -g warden /dev/null /etc/warden/token
       sudoedit /etc/warden/token /etc/warden/warden.json
       sudo install -m 0644 deploy/linux/warden.service /etc/systemd/system/
       warden check && sudo systemctl enable --now warden

3. The example has `"power": { "dry_run": true }`: commands only say what they would do. To allow them, set it to `false` and install `deploy/linux/50-warden.rules` in `/etc/polkit-1/rules.d/`. To forbid them, take the section out.

`ups` reads a UPS from NUT's `upsd`. On an immutable distribution, put the binary where `/usr/local/bin` points and relabel it if SELinux objects (`restorecon -v /usr/local/bin/warden`).
