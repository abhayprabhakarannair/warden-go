// What wardend sends. The states are internal/wire/state.go, the rest is internal/server; docs/api.md describes them.

export interface System { boot_time?: number; load?: number[]; mem_pct?: number; mem_bytes?: number; disks?: Disk[] }
export interface Disk { mount: string; used_pct: number; bytes: number }
export interface Links { active: string; links: Link[]; prefer?: Record<string, string>; routes?: Record<string, Route>; can_route?: boolean }
export interface Link {
  name: string; status: string; degraded?: boolean; loss_pct?: number; latency_ms?: number;
  rx_bps?: number; tx_bps?: number; device?: string; rx_bytes?: number; tx_bytes?: number; cap_bytes?: number; cycle_day?: number;
}
export interface Route { link: string; active: boolean }
export interface Device { ip: string; name?: string; reserved?: boolean; medium?: string; band?: string; signal?: number }
export interface Machine { name: string; power: string; since: number }
export interface UPS { status: string; charge_pct?: number; runtime_min?: number; load_pct?: number; watts?: number }

export interface States {
  system: System;
  links: Links;
  devices: { devices: Device[] };
  wake: { machines: Machine[] };
  adblock: { status: string; domains: number };
  sensors: { temps: { chip: string; label: string; c: number }[] };
  ups: UPS;
  power: Record<string, never>;
}
export interface Module<T> { data?: T; error?: string; at: number }

export interface ArgSpec { name: string; options?: string[] }
export interface CmdSpec { name: string; args?: ArgSpec[] }
export interface Agent {
  name: string; online: boolean; seen: number; reason?: string; version?: string;
  commands: CmdSpec[]; modules: { [M in keyof States]?: Module<States[M]> }; usage?: Record<string, number>;
}

export interface User { name: string; role: 'viewer' | 'admin' }
export interface LogEvent { id: number; agent: string; at: number; kind: string; data: Record<string, unknown> }
export interface Command {
  id: string; agent: string; name: string; args: Record<string, string>; by: string; at: number;
  status: 'sent' | 'ok' | 'failed' | 'lost'; output: string;
}
export interface Job {
  id: number; agent: string; name: string; args: Record<string, string>; by: string; cron: string; next: number;
  enabled: boolean; note: string; last: number; result: string; back: boolean;
}
export interface Alert { id: number; key: string; agent: string; severity: 'warning' | 'critical'; text: string; opened: number; closed: number; muted: boolean }

export interface Hello {
  user: User; version: string; now: number; zone: string; offset: number;
  agents: Agent[]; events: LogEvent[]; commands: Command[]; jobs: Job[]; alerts: Alert[];
}
// Everything /api/stream says, by the name of the event.
export interface Said {
  hello: Hello; beat: null; agent: Agent; removed: string; module: { agent: string; name: keyof States; module: Module<never> };
  event: LogEvent; command: Command; jobs: Job[]; alerts: Alert[];
}

export type Point = [at: number, value: number];
export interface Series { from: number; to: number; step: number; series: Record<string, Point[]> }
export interface UsageRow { link: string; day: string; rx: number; tx: number }
