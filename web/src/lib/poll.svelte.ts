import { home } from './home.svelte';

const last = new Map<string, unknown>(); // so that a page opened again has something to show at once

// What path() answers, asked for again every minute while the component that uses it is there. When the path changes, the
// old data stays, marked as old, until the new is there.
export function poll<T>(path: () => string) {
  const from = $derived(path());
  let got = $state.raw<{ from: string; data: T }>();
  let failed = $state(false);
  $effect(() => {
    const asked = from;
    if (last.has(asked)) got = { from: asked, data: last.get(asked) as T };
    failed = false;
    let timer: ReturnType<typeof setTimeout>, gone = false;
    const ask = async () => {
      try {
        const data = await home.call<T>('GET', asked);
        last.set(asked, data);
        if (gone) return;
        got = { from: asked, data };
        failed = false;
      } catch {
        if (gone) return;
        failed = true;
      }
      timer = setTimeout(ask, failed ? 10_000 : 60_000);
    };
    ask();
    return () => { gone = true; clearTimeout(timer); };
  });
  return {
    get data() { return got?.data; },
    get old() { return !!got && got.from !== from; },
    get failed() { return failed; },
  };
}
export type Polled<T> = ReturnType<typeof poll<T>>;

export const seriesPath = (agent: string, metrics: string[], hours: number, points = 300) =>
  `api/series?${new URLSearchParams([['agent', agent], ['hours', `${hours}`], ['points', `${points}`], ...metrics.map(m => ['metric', m])])}`;
