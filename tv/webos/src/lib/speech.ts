// The browser's own speech recognition (Web Speech API). Works in desktop browsers, also over plain http;
// LG refuses the microphone to sideloaded TV apps on webOS 26.

export type SpeechFailure = 'unsupported' | 'blocked' | 'noMic' | 'silent' | 'failed';

export interface SpeechHandlers {
  /** the microphone is open */
  onStart: () => void;
  /** what was understood so far */
  onText: (text: string) => void;
  onDone: (text: string) => void;
  onFail: (why: SpeechFailure) => void;
}

interface Recognition {
  lang: string;
  interimResults: boolean;
  onstart: (() => void) | null;
  onresult: ((e: { results: ArrayLike<ArrayLike<{ transcript: string }> & { isFinal: boolean }> }) => void) | null;
  onerror: ((e: { error: string }) => void) | null;
  onend: (() => void) | null;
  start(): void;
  abort(): void;
}

const SILENCE_MS = 15000;

const FAILURES: Record<string, SpeechFailure> = {
  'not-allowed': 'blocked',
  'service-not-allowed': 'blocked',
  'audio-capture': 'noMic',
  'no-speech': 'silent',
};

/** Listens for one phrase. The returned function stops it without another callback. */
export function listen(lang: string, on: SpeechHandlers): () => void {
  const w = window as Window & { SpeechRecognition?: new () => Recognition; webkitSpeechRecognition?: new () => Recognition };
  const Ctor = w.SpeechRecognition || w.webkitSpeechRecognition;
  let rec: Recognition | null = null;
  let text = '';
  let over = false;
  let timer = 0;

  const stop = () => {
    over = true;
    clearTimeout(timer);
    try {
      if (rec) rec.abort();
    } catch {
      /* not started */
    }
  };
  const finish = (why: SpeechFailure) => {
    if (over) return;
    stop();
    if (text) on.onDone(text);
    else on.onFail(why);
  };

  if (!Ctor) {
    timer = window.setTimeout(() => finish('unsupported'), 0);
    return stop;
  }
  try {
    rec = new Ctor();
    rec.lang = lang;
    rec.interimResults = true;
    rec.onstart = () => {
      if (over) return;
      timer = window.setTimeout(() => finish('silent'), SILENCE_MS);
      on.onStart();
    };
    rec.onresult = e => {
      if (over) return;
      const parts = Array.prototype.slice.call(e.results) as typeof e.results[number][];
      text = parts.map(r => r[0].transcript).join(' ').replace(/\s+/g, ' ').trim();
      if (!text) return;
      if (parts[parts.length - 1].isFinal) finish('failed');
      else on.onText(text);
    };
    rec.onerror = e => finish(FAILURES[e.error] || 'failed');
    // Some browsers refuse by ending without an error
    rec.onend = () => finish('blocked');
    rec.start();
  } catch {
    timer = window.setTimeout(() => finish('blocked'), 0);
  }
  return stop;
}
