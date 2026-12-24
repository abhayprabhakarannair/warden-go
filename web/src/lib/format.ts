// Numbers and times as people read them.

type Maybe = number | null | undefined;

const units = (names: string[], base: number, digits: number) => (n: Maybe) => {
  if (n == null || !isFinite(n)) return '–';
  let i = 0;
  while (Math.abs(n) >= base && i < names.length - 1) { n /= base; i++; }
  const round = i === 0 || n >= 99.95 ? Math.round(n) : +n.toFixed(digits);
  return round >= base && i < names.length - 1 ? `1 ${names[i + 1]}` : `${round} ${names[i]}`;
};
export const bytes = units(['B', 'kB', 'MB', 'GB', 'TB', 'PB'], 1000, 1);
// Memory is sold in powers of two, whatever the label says.
export const memory = units(['B', 'KB', 'MB', 'GB', 'TB'], 1024, 0);
export const bits = units(['bit/s', 'kbit/s', 'Mbit/s', 'Gbit/s'], 1000, 1);
export const percent = (n: Maybe) => (n == null ? '–' : `${n < 10 ? +n.toFixed(1) : Math.round(n)} %`);
export const ms = (n: Maybe) => (n == null ? '–' : `${Math.round(n)} ms`);
export const degrees = (n: Maybe) => (n == null ? '–' : `${Math.round(n)} °C`);
export const plain = (n: Maybe) => (n == null ? '–' : `${+n.toFixed(2)}`);

export const upper = (s: string) => s.slice(0, 1).toUpperCase() + s.slice(1);
export const list = (names: string[]) => (names.length < 2 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`);

export const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;

export function duration(millis: number) {
  const s = Math.max(0, Math.round(millis / 1000));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 86400) {
    const m = Math.floor((s % 3600) / 60);
    return `${Math.floor(s / 3600)} h${m ? ` ${m} min` : ''}`;
  }
  const h = Math.floor((s % 86400) / 3600);
  return `${Math.floor(s / 86400)} d${h ? ` ${h} h` : ''}`;
}
export const ago = (t: number, now: number) => (now - t < 10_000 ? 'just now' : `${duration(now - t)} ago`);

const time = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' });
const shortDate = new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short' });
const weekday = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short' });
const both = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });

export const clock = (t: number) => time.format(t);
export const date = (t: number | Date) => shortDate.format(t);
export const longDate = (t: number | Date) => weekday.format(t);
export const dateTime = (t: number) => both.format(t);

export function day(t: number, now: number) {
  const days = new Date(now), key = new Date(t).toDateString();
  for (const [shift, name] of [[0, 'Today'], [-1, 'Yesterday'], [2, 'Tomorrow']] as const) {
    days.setDate(days.getDate() + shift);
    if (days.toDateString() === key) return name;
  }
  return longDate(t);
}
export const at = (t: number, now: number) => (day(t, now) === 'Today' ? clock(t) : `${day(t, now)} ${clock(t)}`);
