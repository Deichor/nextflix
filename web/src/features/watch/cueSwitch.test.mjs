import { test } from 'node:test';
import assert from 'node:assert/strict';
import { activeCues } from './cueLookup.ts';
import { CueFeed, switchCues } from './cueSwitch.ts';

const cue = (start, end, text) => ({ start, end, text });
// A line of 3 s every 4 s: "l0" 0-3, "l1" 4-7, ...
const lines = (shift = 0, n = 60) => Array.from({ length: n }, (_, i) => cue(i * 4 + shift, i * 4 + 3 + shift, `l${i}`));

/** Plays from `from` to `to` (0.1 s steps), the proven list from `at` on; what showed: [text, from, to] */
function play(old, proven, at, { from = 0, to = 60, step = 0.1 } = {}) {
  const feed = new CueFeed(activeCues);
  const out = [];
  let last = '';
  for (let i = 0; from + i * step < to; i++) {
    const t = Math.round((from + i * step) * 100) / 100;
    const text = feed.at('a', t < at ? old : proven, t >= at, t).shown.map(c => c.text).join('+');
    if (text !== last) {
      if (last) out[out.length - 1][2] = t;
      if (text) out.push([text, t, to]);
      last = text;
    }
  }
  return out;
}
const texts = out => out.map(x => x[0]);
const once = out => assert.equal(new Set(texts(out)).size, out.length, texts(out).join(' '));

test('a small move: the line on screen goes on to its proven end, every line shows once and on time', () => {
  const out = play(lines(0), lines(0.4), 21.5, { to: 40 });
  once(out);
  assert.deepEqual(texts(out), Array.from({ length: 10 }, (_, i) => `l${i}`));
  assert.deepEqual(out[5], ['l5', 20, 23.4]);
  assert.deepEqual(out[6], ['l6', 24.4, 27.4]);
});

test('the subtitle was early: lines just shown do not come again, the one on screen stays to its old end', () => {
  // l5 (20-23) on screen at 21.5; the proven list has l4 at 21-24 and l5 at 25-28
  const out = play(lines(0), lines(5), 21.5, { to: 45 });
  once(out);
  assert.deepEqual(out[5], ['l5', 20, 23]);
  assert.deepEqual(out[6], ['l6', 29, 32]);
});

test('the subtitle was late: the line on screen stays to its end, the next one waits for it', () => {
  // l5 (25-28) on screen at 26; the proven list has l6 at 24-27 and l7 at 28-31
  const out = play(lines(5), lines(0), 26, { to: 45 });
  once(out);
  assert.deepEqual(out[5], ['l5', 25, 28]);
  assert.deepEqual(out[6], ['l7', 28, 31]);
  // One with enough time left after it starts late
  const late = play([cue(10, 13, 'a'), cue(20, 21, 'z')], [cue(5, 8, 'a'), cue(12, 15, 'b'), cue(17, 18, 'z')], 11, { to: 25 });
  assert.deepEqual(late, [['a', 10, 13], ['b', 13, 15], ['z', 17, 18]]);
});

test('a short line that would be over by then shows beside the held one', () => {
  const out = play([cue(10, 14, 'a')], [cue(5, 9, 'a'), cue(12, 13, 'b')], 11, { to: 20 });
  assert.deepEqual(texts(out), ['a', 'a+b', 'a']);
  assert.equal(out[2][2], 14);
});

test('a line the proven list does not have goes at once', () => {
  const out = play([cue(10, 14, 'a')], [cue(16, 18, 'b')], 11, { to: 20 });
  assert.deepEqual(out, [['a', 10, 11], ['b', 16, 18]]);
});

test('moves of 1, 5 and 20 s, early and late: no long gap, only lines just shown are skipped', () => {
  for (const shift of [1, 5, 20, -1, -5, -20]) {
    for (let at = 41; at < 45; at += 0.5) {
      const proven = lines(shift);
      const out = play(lines(0), proven, at, { to: 90 });
      const name = `${shift} s, switched at ${at}`;
      // The longest gap: under 3 s, the skipped line's own 3 s and its pause of 1 s
      const after = out.filter(x => x[2] >= at);
      for (let i = 1; i < after.length; i++) assert.ok(after[i][1] - after[i - 1][2] < 3 + 3 + 1, `${name}: ${after}`);
      // A proven line is missing only when it was on screen less than 3 s before it (or its time ran out behind the held line)
      const held = out.find(x => x[1] < at && x[2] >= at);
      for (const n of proven.filter(x => x.start >= at && x.end < 90)) {
        if (out.some(x => x[0].split('+').includes(n.text) && x[1] >= n.start - 0.05 && x[1] < n.end)) continue;
        const was = out.find(x => x[0] === n.text && x[1] < at);
        assert.ok((was && n.start < was[2] + 3.05) || (held && n.end < held[2] + 1), `${name}: ${n.text} missing in ${out.join(' ')}`);
      }
    }
  }
});

test('20 s early: the lines shown long ago come again at their proven time', () => {
  const out = play(lines(0), lines(20), 41.5, { to: 60 });
  // l10 (40-43) stays to its end, then l6 (44-47) and the rest again
  assert.deepEqual(out.slice(10, 14), [['l10', 40, 43], ['l6', 44, 47], ['l7', 48, 51], ['l8', 52, 55]]);
});

test('the limit: a line back 3 s after it left shows again, one back sooner does not', () => {
  const old = [cue(10, 12, 'a'), cue(30, 32, 'z')];
  const at = shift => play(old, old.map(c => cue(c.start + shift, c.end + shift, c.text)), 13, { to: 29 });
  assert.deepEqual(at(4.9), [['a', 10, 12]]);
  assert.deepEqual(at(5), [['a', 10, 12], ['a', 15, 17]]);
});

test('a switch between two lines shows nothing again', () => {
  const out = play(lines(0), lines(2), 23.5, { to: 40 });
  once(out);
  assert.deepEqual(out[6], ['l6', 26, 29]);
});

test('a line said more than once is matched at its moved place only', () => {
  const old = [cue(10, 11, 'Yes.'), cue(14, 15, 'Yes.'), cue(18, 19, 'other'), cue(30, 31, 'Yes.')];
  const next = old.map(c => cue(c.start + 3, c.end + 3, c.text));
  const { list } = switchCues(old, next, old.slice(0, 2), 15.5);
  assert.deepEqual(list.map(c => c.start), [21, 33]);
});

test('after a seek back the proven list counts as it is', () => {
  const feed = new CueFeed(activeCues);
  const old = lines(0);
  const proven = lines(5);
  for (let t = 16; t < 21.5; t += 0.1) feed.at('a', old, false, t);
  assert.deepEqual(feed.at('a', proven, true, 21.5).shown.map(c => c.text), ['l5']);
  assert.deepEqual(feed.at('a', proven, true, 9.5).shown.map(c => c.text), ['l1']);
  // l4 (21-24) plays now: before the seek it had shown
  for (let t = 9.6; t < 22; t += 0.1) feed.at('a', proven, true, t);
  assert.deepEqual(feed.at('a', proven, true, 22).shown.map(c => c.text), ['l4']);
  assert.equal(feed.at('a', proven, true, 22.1).list, proven);
});

test('lines before the last seek were not seen: they show at their proven time', () => {
  const out = play(lines(0), lines(5), 21.5, { from: 20, to: 33 });
  // Only l5 was on screen; l4 (21-24) waits for it
  assert.deepEqual(out, [['l5', 20, 23], ['l4', 23, 24], ['l6', 29, 32]]);
});

test('another subtitle, an unproven answer and a first answer are taken as they are', () => {
  const old = lines(0);
  const next = lines(5);
  const feed = new CueFeed(activeCues);
  feed.at('a', old, false, 21);
  assert.equal(feed.at('a', next, false, 21.1).list, next);
  feed.at('a', old, false, 21.2);
  assert.equal(feed.at('b', next, true, 21.3).list, next);
  assert.equal(new CueFeed(activeCues).at('a', next, true, 21).list, next);
  assert.deepEqual(feed.at('b', [], false, 21.4).shown, []);
});
