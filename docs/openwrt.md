# An agent on an OpenWrt router

Written for the TP-Link ER605 v2 (OpenWrt 25.12, mipsle); any router with mwan3 is alike. **Not yet run on a device**: see the end.

1. In the page, under Access, add an agent called `router`.
2. Put these into the image's `files/`:

   | File | From |
   | --- | --- |
   | `/usr/bin/warden` (0755) | `dist/warden-linux-mipsle` |
   | `/etc/init.d/warden` (0755), `/etc/uci-defaults/60-warden`, `/etc/sysctl.d/60-warden.conf` | `deploy/openwrt/files/` |
   | `/etc/warden/warden.json` | `deploy/openwrt/warden.json`, with your own values |
   | `/etc/warden/token` | the token |

   On a running router, copy them, then run `sh /etc/uci-defaults/60-warden; sysctl -p /etc/sysctl.d/60-warden.conf; /etc/init.d/warden start`.
3. Packages: `ca-bundle`, `mwan3`, and `conntrack`, without which a moved device's open connections stall until they time out.
4. `warden check` on the router says whether the configuration is right, `logread -e warden` how it goes.

## The configuration

A section that is there is on; leave out what you don't have. A misspelt key is refused.

- `links`: in failover order. `table` is the link's position among the interfaces in `/etc/config/mwan3`, because mwan3 numbers its routing tables that way. `prefer` only tells the page which devices mwan3 itself sends over another link first.
- `links.helper`: the socket of the root helper. Without it devices can't be moved to another link, and `devices` can't read the reservations.
- Latency needs `option check_quality '1'` on mwan3's interfaces; loss works without.
- `devices.access_point`: an OpenWrt access point that tells who is on Wi-Fi. It needs an rpcd login that may do no more than this, in `/usr/share/rpcd/acl.d/warden.json` there:

      { "warden": { "read": { "ubus": { "hostapd.*": ["get_clients"] } } } }

  This goes over the LAN unencrypted, so use a password that opens nothing else.

## Check on the device

Tests run against a made-up router, and the helper against a Linux kernel's real rules. These need the real one:

- `ip rule show` has `1500: from <address> lookup <table>` after moving a device, and that device's public address changes.
- `ps w` shows the agent as `warden` and only the helper as `root`.
- `free` before and after: the agent is told to stay within 24 MiB.
