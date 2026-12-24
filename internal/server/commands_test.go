package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

func TestResults(t *testing.T) {
	r := newRig(t, Config{})
	r.store.AddAgent("pc")
	r.syncAgents()
	give := func(id string) {
		if err := r.store.addCommand(CommandLog{ID: id, Agent: "router", Name: "reboot", At: r.time.UnixMilli(), Status: Sent}); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(agent, id, out, failed string) {
		t.Helper()
		if err := r.handle(r.agents[agent], "s", wire.Message{Type: wire.Result, ID: id, Output: out, Error: failed}, r.time); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(id, status, out string) {
		t.Helper()
		list, _ := r.store.Commands(1<<60, 10)
		for _, c := range list {
			if c.ID == id && (c.Status != status || c.Output != out) {
				t.Fatalf("%+v, want %s %q", c, status, out)
			}
		}
	}
	give("a")
	answer("pc", "a", "done", "")
	expect("a", Sent, "") // not its command
	answer("router", "a", "done", "")
	expect("a", OK, "done")
	answer("router", "a", "", "or not")
	expect("a", OK, "done") // the first answer counts

	give("b")
	r.time = r.time.Add(50 * time.Second)
	r.giveUp()
	expect("b", Sent, "")
	r.time = r.time.Add(20 * time.Second)
	r.giveUp()
	expect("b", Lost, "no answer")
	answer("router", "b", "", "broke")
	expect("b", Failed, "broke") // late, but better than not knowing
}

func TestPausedJobs(t *testing.T) {
	r := newRig(t, Config{})
	a := r.agents["router"]
	a.Online, a.Commands = true, []wire.CmdSpec{{Name: "reboot"}} // without a connection, so what is given fails
	if err := r.AddJob(Job{Agent: "router", Name: "reboot", Cron: "* * * * *"}); err != nil {
		t.Fatal(err)
	}
	job := func() Job { list, _ := r.store.Jobs(); return list[0] }
	r.EnableJob(job().ID, false)
	r.time = r.time.Add(time.Hour)
	r.runJobs(t.Context())
	if j := job(); j.Last != 0 || j.Enabled {
		t.Fatalf("%+v", j)
	}
	r.EnableJob(job().ID, true)
	if j := job(); j.Next <= r.time.UnixMilli() || !j.Enabled {
		t.Fatalf("it would make up for the pause: %+v", j)
	}
	r.time = time.UnixMilli(job().Next).Add(grace) // late, but in time
	r.runJobs(t.Context())
	for end := time.Now().Add(5 * time.Second); job().Result == "" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if j := job(); j.Last != r.time.UnixMilli() || !strings.HasPrefix(j.Result, Failed) {
		t.Fatalf("%+v", j)
	}
}

func TestLoginEnds(t *testing.T) {
	r := newRig(t, Config{})
	pw, _ := r.store.AddUser("ann", Admin)
	login := func() func(*http.Request) {
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"name":"ann","password":"`+pw+`"}`)))
		c := w.Result().Cookies()[0]
		return func(q *http.Request) { q.AddCookie(c) }
	}
	open := func(as func(*http.Request), want int) {
		t.Helper()
		if code, _ := r.call("GET", "/api/agents", "", as); code != want {
			t.Fatalf("%d, want %d", code, want)
		}
	}
	one, two := login(), login()
	r.call("POST", "/api/logout", "", one)
	open(one, 401)
	open(two, 200) // another device stays logged in
	r.time = r.time.Add(sessionLife + time.Hour)
	open(two, 401)
	three := login()
	r.store.RemoveUser("ann")
	open(three, 401)
}

func TestWhoDidWhat(t *testing.T) {
	r := newRig(t, Config{})
	pw, _ := r.store.AddUser("ann", Admin)
	ann := func(q *http.Request) { q.SetBasicAuth("ann", pw) }
	if code, body := r.call("POST", "/api/agents", `{"name":"Bad name"}`, ann); code != 400 || !strings.Contains(body, "lower-case") {
		t.Fatal(code, body)
	}
	r.call("POST", "/api/agents", `{"name":"pc"}`, ann)
	r.call("DELETE", "/api/agents/pc", "", ann)
	list, _ := r.store.Events("pc", 1<<60, 10)
	if len(list) != 2 || list[0].Kind != "agent_removed" || list[1].Kind != "agent_token_created" || string(list[0].Data) != `{"by":"ann"}` {
		t.Fatalf("%+v", list)
	}
}
