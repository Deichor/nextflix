import { useEffect, useState } from 'react';
import { Mic, MicOff } from 'lucide-react';
import { useI18n, type MessageKey } from '../lib/i18n';
import { listen, type SpeechFailure } from '../lib/speech';
import { isBack, isWebOS } from '../lib/webos';
import { focusDefault, pushKeyHandler } from '../nav/spatial';

interface VoicePanelProps {
  onText: (text: string) => void;
  onClose: () => void;
  /** types with the TV's own keyboard, which has a working mic */
  onKeyboard: () => void;
}

type State = 'opening' | 'listening' | SpeechFailure;

// Title and hint
const FAILED: Record<SpeechFailure, [MessageKey, MessageKey]> = {
  unsupported: ['voice.unsupported', 'voice.otherBrowser'],
  blocked: ['voice.blocked', 'voice.allowPage'],
  noMic: ['voice.noMic', 'voice.connectMic'],
  silent: ['voice.silent', 'voice.say'],
  failed: ['voice.failed', 'voice.tryLater'],
};

// The installed app gets the remote's mic button (lib/voiceSearch.ts), a page in a browser does not
const installed = window.location.protocol === 'file:';

export default function VoicePanel({ onText, onClose, onKeyboard }: VoicePanelProps) {
  const { t, locale } = useI18n();
  const [state, setState] = useState<State>('opening');
  const [heard, setHeard] = useState('');
  const [attempt, setAttempt] = useState(0);
  const failed = state !== 'opening' && state !== 'listening';
  const retry = failed && state !== 'unsupported';

  useEffect(() => {
    setState('opening');
    setHeard('');
    return listen(locale === 'tr' ? 'tr-TR' : 'en-US', {
      onStart: () => setState('listening'),
      onText: setHeard,
      onDone: onText,
      onFail: setState,
    });
    // One session per attempt
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [attempt]);

  useEffect(() => {
    const raf = requestAnimationFrame(() => focusDefault());
    return () => cancelAnimationFrame(raf);
  }, [failed]);

  useEffect(() => pushKeyHandler(e => {
    if (!isBack(e)) return false;
    onClose();
    return true;
  }), [onClose]);

  const title = state === 'opening' ? t('voice.opening')
    : state === 'listening' ? heard || t('voice.listening')
    : t(FAILED[state][0]);
  const hint = state === 'opening' ? t('voice.allow')
    : state === 'listening' ? t('voice.say')
    : t(installed ? 'voice.useRemote' : FAILED[state][1]);

  return (
    <div className="dialog-backdrop voice-panel" data-nav-layer="voice">
      <div className={`voice-orb is-${failed ? 'off' : state}`}>
        <span className="voice-ring" />
        <span className="voice-ring" />
        <span className="voice-ring" />
        <span className="voice-disc">{failed ? <MicOff /> : <Mic />}</span>
      </div>
      <h2 className="voice-title">{title}</h2>
      <p className="voice-hint">{hint}</p>
      <div className="dialog-buttons">
        {retry && (
          <button type="button" className="btn btn-primary" data-nav data-nav-default onClick={() => setAttempt(attempt + 1)}>
            {t('common.retry')}
          </button>
        )}
        {failed && isWebOS() && (
          <button type="button" className="btn btn-secondary" data-nav onClick={onKeyboard}>{t('voice.keyboard')}</button>
        )}
        <button type="button" className="btn btn-secondary" data-nav onClick={onClose}>{t('common.cancel')}</button>
      </div>
    </div>
  );
}
