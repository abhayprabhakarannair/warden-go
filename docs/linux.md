# An agent on a Linux PC

1. In the page, under More, add an agent. If the router can wake this PC, use the same name in both places, and they show as one.
2. Run `./build.sh`, or take the binary from a release, and install:

       sudo useradd --system --shell /usr/sbin/nologin warden
       sudo install -m 0755 dist/warden-linux-amd64 /usr/local/bin/warden
       sudo install -D -m 0644 deploy/linux/warden.json /etc/warden/warden.json
       sudo install -m 0640 -g warden /dev/null /etc/warden/token
       sudoedit /etc/warden/token /etc/warden/warden.json
       sudo install -m 0644 deploy/linux/warden.service /etc/systemd/system/
       sudo -u warden /usr/local/bin/warden check && sudo systemctl enable --now warden

3. The example has `"power": { "dry_run": true }`: commands do nothing and say so. To allow them, set it to `false` and install `deploy/linux/50-warden.rules` in `/etc/polkit-1/rules.d/` (it needs polkit 0.106 or newer, which Debian 12 and Ubuntu 24.04 have). To forbid them, take the section out; but then `wardend` can't tell the PC from a server, and alerts when it is off for long. On a machine that should always be on, `"always_on": true` takes sleep away and makes its silence an alert.

`system.disks` are the mount points to watch, such as `["/", "/home"]`; on an immutable distribution, where `/` is a small image that is always full, `["/var"]`. A UPS is read from NUT's `upsd`: `"ups": { "name": "ups", "addr": "127.0.0.1:3493" }`. Leave out what you don't have: a section that can't work is an alert.

On an immutable distribution, put the binary where `/usr/local/bin` points and relabel it if SELinux objects (`restorecon -v /usr/local/bin/warden`).

To update it, only install the new binary, then `sudo systemctl restart warden`: the other lines above would empty the token.

To take it off again:

    sudo systemctl disable --now warden
    sudo rm -r /usr/local/bin/warden /etc/warden /etc/systemd/system/warden.service /etc/polkit-1/rules.d/50-warden.rules
    sudo userdel warden
