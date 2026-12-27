// The move from the shown lines to the proven ones without a jump: the line on screen stays until its end, a line
// just shown does not come again. Tested in cueSwitch.test.mjs; same as web/src/features/watch/cueSwitch.ts (keep
// both in sync).

interface Cue {
  start: number;
  end: number;
  text: string;
}

// Lines this close to the switch tell how far the new timing moves them
const SHIFT_WINDOW_S = 60;
// A text that comes more than once is the same line only this close to its moved place
const MATCH_S = 2;
// A shown line whose proven start comes this long after it left the screen shows again, at its right time
const REPEAT_AFTER_S = 3;
// A line that waits for the held one shows at least this long
const MIN_SHOW_S = 1;
// A step of the position beyond these is a seek (or a hidden tab): the lines before it count as not shown
const JUMP_BACK_S = 1;
const JUMP_AHEAD_S = 2;

/** Cues by text, null for a text that comes more than once */
function byText(cues: Cue[]): Map<string, Cue | null> {
  const m = new Map<string, Cue | null>();
  for (const c of cues) m.set(c.text, m.has(c.text) ? null : c);
  return m;
}

/**
 * The list to show from t on when `next` replaces `prev`, and until when it differs from `next`.
 * `seen`: the cues of `prev` that were on screen since the last seek.
 */
export function switchCues(prev: Cue[], next: Cue[], seen: Cue[], t: number): { list: Cue[]; until: number } {
  const was = byText(prev);
  const now = byText(next);
  const moves: number[] = [];
  for (const c of prev) {
    const n = now.get(c.text);
    if (n && was.get(c.text) && Math.abs(c.start - t) <= SHIFT_WINDOW_S) moves.push(n.start - c.start);
  }
  moves.sort((a, b) => a - b);
  const shift = moves.length > 0 ? moves[moves.length >> 1] : 0;
  const sameLine = (c: Cue): Cue | undefined => {
    const only = now.get(c.text);
    if (only && was.get(c.text)) return only;
    const at = c.start + shift;
    let best: Cue | undefined;
    for (const n of next) {
      if (n.text === c.text && Math.abs(n.start - at) <= Math.abs((best ? best.start : at + MATCH_S) - at)) best = n;
    }
    return best;
  };

  const shown = new Set<Cue>();
  const held: Cue[] = [];
  // The other lines wait until here
  let free = t;
  let until = t;
  for (const c of seen) {
    const n = sameLine(c);
    if (!n) continue;
    if (n.start < c.end + REPEAT_AFTER_S) {
      shown.add(n);
      until = Math.max(until, n.end);
    }
    if (c.start > t || c.end <= t) continue;
    const goesOn = n.end > t && n.start <= c.end;
    held.push({ start: c.start, end: goesOn ? n.end : c.end, text: c.text });
    free = Math.max(free, goesOn ? n.start : c.end);
  }
  const list = held;
  for (const n of next) {
    if (shown.has(n)) continue;
    if (n.end <= t || n.start >= free) list.push(n);
    else if (n.end - free >= MIN_SHOW_S) list.push({ start: free, end: n.end, text: n.text });
    // Too short to wait: beside the held line, or left out when its time already ran
    else if (n.start > t) list.push(n);
  }
  list.sort((a, b) => a.start - b.start);
  return { list, until: Math.max(until, free) };
}

/** The lines of one overlay over time. `track`: the subtitle's id; `proven`: `cues` are its proven lines. */
export class CueFeed {
  private track: string | null = null;
  private cues: Cue[] = [];
  private seen: Cue[] = [];
  private swap: { list: Cue[]; until: number } | null = null;
  private t = NaN;
  private readonly active: (cues: Cue[], t: number) => Cue[];

  /** active: the cues of a list showing at a time (activeCues) */
  constructor(active: (cues: Cue[], t: number) => Cue[]) {
    this.active = active;
  }

  /** The list that counts at t and its cues showing then */
  at(track: string | null, cues: Cue[], proven: boolean, t: number): { list: Cue[]; shown: Cue[] } {
    if (track !== this.track || t < this.t - JUMP_BACK_S || t > this.t + JUMP_AHEAD_S) {
      this.seen = [];
      this.swap = null;
    }
    if (cues !== this.cues) {
      this.swap = proven && this.seen.length > 0 ? switchCues(this.cues, cues, this.seen, t) : null;
    }
    this.track = track;
    this.cues = cues;
    this.t = t;
    if (this.swap && t >= this.swap.until) this.swap = null;
    const list = this.swap ? this.swap.list : cues;
    const shown = this.active(list, t);
    for (const c of shown) if (this.seen.lastIndexOf(c) < 0) this.seen.push(c);
    return { list, shown };
  }
}
