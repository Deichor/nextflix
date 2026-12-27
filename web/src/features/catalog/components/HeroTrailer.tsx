"use client";

import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Volume2, VolumeX } from 'lucide-react';
import { useT } from '@/shared/i18n';
import { RoundButton } from '@/features/catalog/components/DetailParts';

const YOUTUBE = 'https://www.youtube.com';
// YouTube draws the video's title over the first seconds; the still covers them
const REVEAL_MS = 3000;

interface HeroTrailerProps {
  videoKey: string;
  /** Called when YouTube refuses to play it, so the still image stays */
  onFail: () => void;
}

// Muted YouTube trailer filling its (positioned, 16:9) parent; paused while scrolled out of view
export default function HeroTrailer({ videoKey, onFail }: HeroTrailerProps) {
  const t = useT();
  const boxRef = useRef<HTMLDivElement>(null);
  const frameRef = useRef<HTMLIFrameElement>(null);
  const [playing, setPlaying] = useState(false);
  const [shown, setShown] = useState(false);
  const [muted, setMuted] = useState(true);

  const send = useCallback((message: object) => {
    frameRef.current?.contentWindow?.postMessage(JSON.stringify(message), YOUTUBE);
  }, []);
  const command = useCallback((func: string) => send({ event: 'command', func, args: '' }), [send]);

  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      if (e.origin !== YOUTUBE || e.source !== frameRef.current?.contentWindow) return;
      try {
        const data = JSON.parse(e.data);
        if (data.event === 'onError') onFail();
        else if (data.info === 1 || data.info?.playerState === 1) setPlaying(true);
      } catch {
        /* not a player message */
      }
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [onFail]);

  useEffect(() => {
    if (!playing) return;
    const timer = setTimeout(() => setShown(true), REVEAL_MS);
    return () => clearTimeout(timer);
  }, [playing]);

  useEffect(() => {
    const el = boxRef.current;
    if (!el || !shown) return;
    const obs = new IntersectionObserver(
      ([entry]) => command(entry.intersectionRatio < 0.35 ? 'pauseVideo' : 'playVideo'),
      { threshold: [0, 0.35, 1] },
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, [shown, command]);

  const query = new URLSearchParams({
    autoplay: '1', mute: '1', controls: '0', rel: '0', iv_load_policy: '3', modestbranding: '1', enablejsapi: '1',
    loop: '1', playlist: videoKey, disablekb: '1', fs: '0', cc_load_policy: '0', playsinline: '1',
    origin: window.location.origin,
  });

  return (
    <>
      <div ref={boxRef} className={`pointer-events-none absolute inset-0 overflow-hidden transition-opacity duration-1000 ${shown ? 'opacity-100' : 'opacity-0'}`}>
        <iframe
          ref={frameRef}
          title={t('detail.trailer')}
          src={`${YOUTUBE}/embed/${videoKey}?${query}`}
          allow="autoplay; encrypted-media"
          referrerPolicy="strict-origin-when-cross-origin"
          tabIndex={-1}
          onLoad={() => send({ event: 'listening', id: 1, channel: 'widget' })}
          className="absolute inset-0 h-full w-full scale-[1.35] border-0"
        />
      </div>
      {shown && (
        <RoundButton
          onClick={() => { command(muted ? 'unMute' : 'mute'); setMuted(!muted); }}
          title={t(muted ? 'detail.unmuteTrailer' : 'detail.muteTrailer')}
          className="absolute bottom-3 right-4 z-20 sm:bottom-[12%] sm:right-12"
        >
          {muted ? <VolumeX className="h-5 w-5" /> : <Volume2 className="h-5 w-5" />}
        </RoundButton>
      )}
    </>
  );
}
