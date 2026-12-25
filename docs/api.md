# API

JSON over HTTPS. Log in with HTTP Basic, best as a user of its own: `wardend user add script viewer`. Everything but reading needs an admin.

    curl -u script:… https://warden.example.net/api/agents
    curl -u script:… https://warden.example.net/api/agents/router/commands -d '{"name":"route","args":{"device":"192.0.2.7","link":"lte"},"minutes":120}'

| | |
| --- | --- |
| `GET /api/agents` | every agent: online, state of its modules, commands it takes |
| `POST /api/agents/{agent}/commands` | `{name, args}`; waits up to 15 s and returns the command with `status`: `ok`, `failed`, or `sent` when no answer came in time. `lost` means the connection broke on the way or no answer came within a minute, so it may have happened. 409 if the agent is offline: nothing was sent. `route` also takes `minutes` |
| `GET /api/events?agent=&before=&limit=` | what happened, newest first; `limit` is 100 unless given, at most 500 |
| `GET /api/commands?before=&limit=` | what was asked, by whom, and what came of it; `limit` as above |
| `GET /api/series?agent=&metric=&hours=&points=` | averages over time; repeat `metric` for up to 16. `hours` is 24 unless given and at most 9600, `points` 300 and at most 2000. Names are those in `/metrics` with `:` before the part, such as `rx:lte` |
| `GET /api/usage?agent=&days=` | bytes per link and day; `days` is 30 unless given, at most 400 |
| `POST /api/jobs` | `{agent, name, args, note}` with `cron` or `next` (epoch ms); `PATCH /api/jobs/{id}` `{enabled}`; `DELETE` |
| `POST /api/mutes` | `{key, muted}`, an alert's key. Until it has been over for a day, nothing is sent about it |
| `POST /api/agents` | `{name}`: a token for a new agent, or a new one for an old agent; `DELETE /api/agents/{agent}` |
| `GET /api/stream` | server-sent events: `hello` with everything, then each change |
| `GET /metrics` | the latest readings for Prometheus |
| `GET /healthz` | no login; 200 while `wardend` can do its work, 503 when it can't use its database |

Errors are `{"error": "…"}`, except where no handler is reached, which is plain text: 404 for a path that doesn't exist, 405 for a wrong method, 403 for a request from another site. Times are epoch milliseconds.
