// A cue with several speakers ("- Yes. - No.") is translated one speaker at a time: given both, the model invents
// answers. A dash is a speaker's when it opens a line of the cue, ends the cue, or, in a cue that opens with one,
// follows the end of a sentence. All others stay in the text: "well-known", "9 - 5", "I thought - never mind", "-5".
const DASH = /(^|\s+)(?:[-–—]+\s+)*[-–—]+(?![-–—\d])\s*/g;
const SENTENCE_END = /(?:[.!?…)\]♪]|--|—)["”'’]*$/;

// Returns [dash, text, dash, text, ...]; joined it is the line again.
export function split(line) {
  const parts = [];
  let from = 0;
  let dash = '';
  let speakers = false;
  for (const m of line.matchAll(DASH)) {
    const end = m.index + m[0].length;
    const text = line.slice(from, m.index);
    const opens = m.index === 0 || m[1].includes('\n');
    if (!opens && end !== line.length && !(speakers && SENTENCE_END.test(text))) continue;
    if (m.index > 0) parts.push(dash, text);
    speakers ||= opens;
    dash = m[0];
    from = end;
  }
  parts.push(dash, line.slice(from));
  return parts;
}

const LEADING = /^(?:\s*[-–—]+(?![-–—\d]))+\s*/;
const FREE = /(?<=^|\s)[-–—]+(?![-–—\d])/g;
const count = (text) => text.match(FREE)?.length ?? 0;

// clean repairs what the model does to one text of split, which never starts with a dash.
export function clean(source, target) {
  // It invents text for a source without a letter or digit ("♪", "...")
  if (!/[\p{L}\p{N}]/u.test(source)) return source;
  // It writes "#" for a music sign, which its vocabulary lacks
  const sign = source.match(/[♩-♯]/)?.[0];
  if (sign && !source.includes('#')) target = target.replaceAll('#', sign);
  // It likes to put dashes in front of sentences
  target = target.replace(LEADING, '');
  const extra = () => count(target) > count(source);
  for (const [dash, instead] of [
    [/([.!?…]["”’']?)\s+[-–—]+(?![-–—\d])\s*/, '$1 '],
    [/(\d)\s+[-–—]+\s+(?=\d)/, '$1-'],
    [/\s+[-–—]+$/, '-'],
    [/\s+[-–—]+(?![-–—\d])\s*/, ', '],
  ]) while (extra() && dash.test(target)) target = target.replace(dash, instead);
  // and may turn a dash inside a sentence into a comma: the comma nearest to its place becomes the dash again
  for (const dash of [...source.matchAll(FREE)].slice(count(target))) {
    const off = (m) => Math.abs(m.index / target.length - dash.index / source.length);
    const comma = [...target.matchAll(/,(?=\s)/g)].sort((a, b) => off(a) - off(b))[0];
    if (comma) target = `${target.slice(0, comma.index)} ${dash[0]}${target.slice(comma.index + 1)}`;
  }
  return target.trimEnd();
}
