package modules

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

func text(t *testing.T, v any, err error) string {
	t.Helper()
	if err != nil {
		return "error: " + err.Error()
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSystem(t *testing.T) {
	w := newWorld(t)
	s := &System{Host: w.host, Disks: []string{"/", "/gone"}}
	w.host.Disk = func(mount string) (float64, float64, bool) { return 1000, 63.84, mount == "/" }
	if _, err := s.Poll(t.Context()); err == nil {
		t.Fatal("made something up without /proc")
	}
	w.write("/proc/stat", "cpu 1 2 3\nbtime 1700000004\nprocesses 5\n")
	w.write("/proc/loadavg", "0.21 0.18 0.12 1/90 1\n")
	w.write("/proc/meminfo", "MemTotal:  1000 kB\nMemFree:  100 kB\nMemAvailable:  251 kB\n")
	v, err := s.Poll(t.Context())
	want := `{"boot_time":1700000000,"load":[0.21,0.18,0.12],"mem_pct":74.9,"mem_bytes":1024000,"disks":[{"mount":"/","used_pct":63.8,"bytes":1000}]}`
	if got := text(t, v, err); got != want {
		t.Fatal(got)
	}
	w.write("/proc/loadavg", "x y z\n")
	if v, err := s.Poll(t.Context()); err != nil || v.(wire.System).Load != nil {
		t.Fatal(v, err)
	}
}

func TestSensors(t *testing.T) {
	w := newWorld(t)
	for path, text := range map[string]string{
		"hwmon0/name": "k10temp", "hwmon0/temp1_input": "61600", "hwmon0/temp1_label": "Tctl",
		"hwmon1/temp1_input": "41000", // neither a name nor a label
		"hwmon2/name":        "board", "hwmon2/temp1_input": "-128000", "hwmon2/temp2_input": "",
	} {
		w.write("/sys/class/hwmon/"+path, text+"\n")
	}
	v, err := (&Sensors{Host: w.host}).Poll(t.Context())
	if got := text(t, v, err); got != `{"temps":[{"chip":"k10temp","label":"Tctl","c":62},{"chip":"hwmon1","label":"temp1","c":41}]}` {
		t.Fatal(got)
	}
}

func TestAdblock(t *testing.T) {
	w := newWorld(t)
	a := &Adblock{Host: w.host}
	if _, err := a.Poll(t.Context()); err == nil {
		t.Fatal("no file and no error")
	}
	for in, want := range map[string]string{
		`{"adblock_status":"enabled","blocked_domains":"237,142"}`: `{"status":"enabled","domains":237142}`,
		`{"adblock_status":"enabled","blocked_domains":1200000}`:   `{"status":"enabled","domains":1200000}`,
		`{"adblock_status":"error","blocked_domains":"-"}`:         `{"status":"error","domains":0}`,
		`{"adblock_status":"running"}`:                             `{"status":"running","domains":0}`,
	} {
		w.write("/var/run/adblock/adblock.runtime.json", in)
		v, err := a.Poll(t.Context())
		if got := text(t, v, err); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestUPS(t *testing.T) {
	var answer string
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if q, _ := bufio.NewReader(c).ReadString('\n'); q == "LIST VAR ups\n" {
				fmt.Fprint(c, answer)
			}
			c.Close()
		}
	}()
	w := newWorld(t)
	u := &UPS{Emit: w.emit, UPS: "ups", Addr: l.Addr().String()}
	for _, c := range []struct{ vars, want, event string }{
		{"ups.status=OL CHRG|battery.charge=100|battery.runtime=2340|ups.load=23|ups.realpower.nominal=865",
			`{"status":"mains","charge_pct":100,"runtime_min":39,"load_pct":23,"watts":199}`, ""},
		{"ups.status=OB DISCHRG|battery.charge=84", `{"status":"battery","charge_pct":84}`, "ups_battery"},
		{"ups.status=OB DISCHRG LB|battery.charge=nan", `{"status":"low"}`, "ups_low"},
		{"ups.status=FSD", `{"status":"unknown"}`, ""},
		{"ups.status=OL", `{"status":"mains"}`, "ups_mains"},
	} {
		answer = "BEGIN LIST VAR ups\n"
		for _, v := range strings.Split(c.vars, "|") {
			key, value, _ := strings.Cut(v, "=")
			answer += fmt.Sprintf("VAR ups %s %q\n", key, value)
		}
		answer += "END LIST VAR ups\n"
		v, err := u.Poll(t.Context())
		if got := text(t, v, err); got != c.want {
			t.Errorf("%s: %s", c.vars, got)
		}
		if c.event == "" {
			w.expect()
		} else {
			w.expect(c.event)
		}
	}
	for in, want := range map[string]string{"ERR DATA-STALE\n": "DATA-STALE", "BEGIN LIST VAR ups\nVAR ups ups.status \"OL\"\n": "cut short"} {
		answer = in
		if _, err := u.Poll(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestPower(t *testing.T) {
	w := newWorld(t)
	var did []string
	var fail error
	w.host.Run = func(_ context.Context, argv ...string) (string, error) {
		did = append(did, strings.Join(argv, " "))
		return "", fail
	}
	p := &Power{Host: w.host, Emit: w.emit, Leave: func(why string) { did = append(did, "bye "+why) }}
	do := func(name string) string {
		t.Helper()
		did = nil
		for _, c := range p.Commands() {
			if c.Name == name {
				if _, err := c.Run(t.Context(), nil); err != nil || did != nil {
					t.Fatal("it acted before its answer was out", did, err)
				}
				c.After(t.Context())
				return strings.Join(did, ", ")
			}
		}
		return "no such command"
	}
	if got := do("shutdown"); got != "bye shutdown, systemctl poweroff --check-inhibitors=no" {
		t.Fatal(got)
	}
	w.expect()
	fail = errors.New("access denied")
	if got := do("suspend"); got != "bye suspend, systemctl suspend --check-inhibitors=no, bye " {
		t.Fatal(got) // it stays, so it takes the goodbye back
	}
	w.expect("power_failed")
	p.DryRun = true
	did = nil
	if out, err := p.Commands()[0].Run(t.Context(), nil); err == nil || did != nil {
		t.Fatal("a dry run looks like the real thing: ", out, did) // the agent does no After when Run fails
	}
	p.Awake = true
	if got := do("suspend"); got != "no such command" {
		t.Fatal(got)
	}
}

func TestCheckFiles(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	os.WriteFile(token, []byte("wa_x\n"), 0o600)
	empty := filepath.Join(dir, "empty")
	os.WriteFile(empty, nil, 0o600)
	for _, c := range []struct{ conf, err string }{
		{`{"sensors":{},"server":"https://warden.example.net","token_file":"` + token + `"}`, ""},
		{`{"sensors":{},"server":"http://warden.example.net","token_file":"` + token + `"}`, "https"},
		{`{"sensors":{},"server":"","token_file":"` + token + `"}`, "not a URL"},
		{`{"sensors":{},"server":"https://warden.example.net","token_file":"` + empty + `"}`, "empty"},
		{`{"sensors":{},"server":"https://warden.example.net","token_file":"` + token + `","ca_file":"` + empty + `"}`, "no certificate"},
		{`{"sensors":{},"server":"https://warden.example.net","token_file":"` + token + `","devices":{"lan":"192.0.2.0/24","access_point":{"url":"http://192.0.2.2","password_file":"/nope"}}}`, "/nope"},
		{`{"sensors":{},"server":"https://warden.example.net"}`, "token_file"},
		{`{"system":{"disks":["/","/hoem"]},"server":"https://warden.example.net","token_file":"` + token + `"}`, "/hoem"},
	} {
		path := filepath.Join(dir, "c.json")
		os.WriteFile(path, []byte(c.conf), 0o600)
		conf, err := Load(path)
		if err == nil {
			err = conf.CheckFiles()
		}
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: %v", c.conf, err)
		}
	}
}

// The configuration builds what it says, and nothing it doesn't.
func TestBuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(path, []byte(`{"power":{"dry_run":true,"always_on":true},"sensors":{}}`), 0o600)
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Build(agent.New("test", newWorld(t).host), newWorld(t).host); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Helper(nil); err == nil {
		t.Fatal("a root helper nobody configured")
	}
}

// An access point that knows one phone, and forgets sessions.
func TestPhones(t *testing.T) {
	w := newWorld(t)
	phone, logins := true, 0
	ap := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var q struct {
			Method string
			Params []any
		}
		json.NewDecoder(r.Body).Decode(&q)
		session := fmt.Sprintf("s%d", (logins+1)/2) // each is good for two logins' time
		result := `[6]`
		switch {
		case q.Method == "list":
			result = `{"hostapd.phy0-ap0":{}}`
		case q.Params[2] == "login":
			logins += 2
			result = fmt.Sprintf(`[0,{"ubus_rpc_session":"s%d"}]`, logins/2)
		case q.Params[0] == session && phone:
			result = `[0,{"freq":5180,"clients":{"02:00:00:00:00:0A":{"signal":-50}}}]`
		case q.Params[0] == session:
			result = `[0,{"freq":5180,"clients":{}}]`
		}
		fmt.Fprintf(rw, `{"jsonrpc":"2.0","id":1,"result":%s}`, result)
	}))
	defer ap.Close()
	w.write("/etc/warden/ap-password", "x\n")
	state := "REACHABLE"
	w.host.Run = func(_ context.Context, argv ...string) (string, error) {
		return "192.0.2.5 dev br-lan lladdr 02:00:00:00:00:05 " + state + "\n192.0.2.10 dev br-lan lladdr 02:00:00:00:00:0a " + state + "\n", nil
	}
	w.host.Ping = func(context.Context, string) (bool, error) { return false, nil }
	d := &Devices{Host: w.host, Emit: w.emit, LAN: netip.MustParsePrefix("192.0.2.0/24"),
		AP:       &AccessPoint{URL: ap.URL, User: "warden", PasswordFile: w.host.Path("/etc/warden/ap-password")},
		Reserved: func(context.Context) (map[string]string, error) { return nil, nil }}
	poll := func() (s string) {
		out, err := d.Poll(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range out.(wire.Devices).Devices {
			s += strings.TrimSpace(x.IP+" "+x.Medium+" "+x.Band) + ", "
		}
		return s
	}
	both := "192.0.2.5 wired, 192.0.2.10 wifi 5 GHz, "
	if got := poll(); got != both {
		t.Fatal(got)
	}
	d.AP.session = "expired"
	if got := poll(); got != both {
		t.Fatal(got)
	}
	phone = false
	for _, state = range []string{"REACHABLE", "STALE", "DELAY", "PROBE"} { // as the kernel goes through them
		w.now = w.now.Add(5 * time.Second)
		if got := poll(); got != both {
			t.Fatalf("%s: a phone that left shows as %s", state, got)
		}
	}
	w.now = w.now.Add(linger)
	state = "PROBE"
	poll()
	w.expect("device_left")
}
