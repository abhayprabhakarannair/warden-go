# An agent on an OpenWrt router

Written for the TP-Link ER605 v2 (OpenWrt 25.12, mipsle). Any router with mwan3 is alike, but take the binary for its CPU: `mipsle`, `arm64` or `amd64`; another needs a line in `build.sh`. **Run on OpenWrt 25.12 in a container, not yet on a device**: see the end.

1. In the page, under More, add an agent called `router`.
2. Put these into the image's `files/`:

   (`dist/` is what `./build.sh` makes; a release has the same files.)

   | File | From |
   | --- | --- |
   | `/usr/bin/warden` (0755) | `dist/warden-linux-mipsle` |
   | `/etc/init.d/warden` (0755), `/etc/uci-defaults/60-warden`, `/etc/sysctl.d/60-warden.conf` | `deploy/openwrt/files/` |
   | `/etc/warden/warden.json` | `deploy/openwrt/warden.json`, with your own values |
   | `/etc/warden/token` (0600) | the token |
   | `/etc/warden/ap-password` (0600) | only with `access_point` |

   Set the modes before building the image: it keeps them in `/rom`, where a later `chmod` doesn't reach. Secrets that come from elsewhere, such as an encrypted archive unpacked at first boot, must be there before `60-warden` runs, or run it again after.

   On a running router, copy them, then run `sh /etc/uci-defaults/60-warden; sysctl -p /etc/sysctl.d/60-warden.conf; /etc/init.d/warden start`. An upgrade (`sysupgrade`) removes them again unless `/etc/sysupgrade.conf` lists them:

       /usr/bin/warden
       /etc/init.d/warden
       /etc/sysctl.d/60-warden.conf
       /etc/warden/

   It doesn't keep that the service is enabled: after it, run `/etc/init.d/warden enable; /etc/init.d/warden start`.
3. Packages: `ca-bundle`, `mwan3`, and `conntrack`, without which a moved device's open connections stall until they time out.
4. `warden check` on the router says whether the configuration is right, `logread -e warden` how it goes.

## The configuration

A section that is there is on; leave out what you don't have. A misspelt key is refused.

- `links`: in failover order. `interface` is the name in `/etc/config/mwan3`, `device` the one in `/sys/class/net` whose bytes are counted. `prefer` only tells the page which devices mwan3 itself sends over another link first.
- `links.helper`: the socket of the root helper. Without it devices can't be moved to another link, and `devices` can't read the reservations.
- Latency needs `option check_quality '1'` on mwan3's interfaces; loss works without. Both are over the last three minutes, so give the interfaces `option interval '2'` and `option timeout '2'` for them to mean much: the defaults, 10 and 4, make few pings.
- `devices.access_point`: an OpenWrt access point that tells who is on Wi-Fi. It needs the packages `rpcd`, `uhttpd` and `uhttpd-mod-ubus`, and a login that may do no more than this, in `/usr/share/rpcd/acl.d/warden.json`:

      { "warden": { "read": { "ubus": { "hostapd.*": ["get_clients"] } } } }

  and in `/etc/config/rpcd`, with the hash that `uhttpd -m <password>` prints:

      config login
              option username 'warden'
              option password '$1$…'
              list read 'warden'

  This goes over the LAN unencrypted, so use a password that opens nothing else.

- If the control plane's name resolves to a private address, dnsmasq's rebind protection drops the answer: add the name to `list rebind_domain` in `/etc/config/dhcp` and run `/etc/init.d/dnsmasq restart`.

To take it off again: `/etc/init.d/warden stop; /etc/init.d/warden disable`, then remove the files above. Stopping the helper removes its rules.

## Check on the device

The tests run against a made-up router. The service, the helper's rules and mwan3's files were also tried on OpenWrt 25.12 in a container. These need the real one:

- `ip rule show` has `1500: from <address> lookup <table>` after moving a device, and that device's public address changes.
- `ps w` shows the agent as `warden` and only the helper as `root`.
- `free` before and after: the agent is told to stay within 24 MiB.
