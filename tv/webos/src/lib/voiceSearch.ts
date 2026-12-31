// The remote's mic button: webOS recognizes the speech and hands the text to the app as launch parameters
// (`inAppVoiceIntent` in appinfo.json). Undocumented by LG; the app itself gets no microphone access.

const MAX_LENGTH = 60;

type Json = Record<string, unknown>;

function decode(raw: unknown): unknown {
  if (typeof raw !== 'string') return raw;
  try {
    return JSON.parse(raw);
  } catch {
    return raw;
  }
}

const isObject = (v: unknown): v is Json => !!v && typeof v === 'object' && !Array.isArray(v);

/** The spoken title in webOS launch parameters, '' when they carry none. */
export function voiceText(raw: unknown): string {
  const params = decode(raw);
  if (!isObject(params)) return '';
  // Some firmwares put the fields at the top level instead of under contentTarget
  const target = decode(params.contentTarget || params.target || params);
  let text: unknown = '';
  if (isObject(target)) {
    if (target.intent === 'SearchContent' || target.intent === 'PlayContent') text = target.intentParam;
  } else if (typeof target === 'string' && target.indexOf('q=') === 0) {
    text = target.slice(2);
    try {
      text = decodeURIComponent((text as string).replace(/\+/g, ' '));
    } catch {
      /* not encoded */
    }
  }
  // An unfilled template ("$INTENT_PARAM") is not a search
  if (typeof text !== 'string' || text.charAt(0) === '$') return '';
  return text.replace(/\s+/g, ' ').trim().slice(0, MAX_LENGTH);
}

let pending = '';
let listener: (() => void) | null = null;

function receive(raw: unknown) {
  const text = voiceText(raw);
  if (!text) return;
  pending = text;
  if (listener) listener();
}

/** Call once at startup, before the first render. */
export function installVoiceSearch(): void {
  const w = window as Window & { webOSSystem?: { launchParams?: string }; PalmSystem?: { launchParams?: string } };
  const system = w.webOSSystem || w.PalmSystem;
  if (system) receive(system.launchParams);
  const onLaunch = (e: Event) => receive((e as CustomEvent).detail);
  document.addEventListener('webOSLaunch', onLaunch);
  document.addEventListener('webOSRelaunch', onLaunch);
}

/** The waiting voice search, once. It stays waiting until a screen can show it (a profile is picked). */
export function takeVoiceSearch(): string {
  const text = pending;
  pending = '';
  return text;
}

export function onVoiceSearch(fn: () => void): () => void {
  listener = fn;
  return () => { if (listener === fn) listener = null; };
}
