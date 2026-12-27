"use client";

import React, { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { AnimatePresence, MotionConfig, motion, useIsPresent } from 'framer-motion';
import { X } from 'lucide-react';
import TitleDetail from '@/features/catalog/components/TitleDetail';
import { type TitleRef, closeTitle, titleKey, useOpenTitle } from '@/features/catalog/titleModal';
import TorrentStreamPlayer from '@/features/watch/components/LazyTorrentStreamPlayer';
import type { PlayRequest, SeasonInfo } from '@/features/watch/api';
import { loadProgress } from '@/features/watch/progressStore';
import { useScrollLock } from '@/features/watch/useScrollLock';
import { useActiveProfile } from '@/shared/lib/profile';
import { useT } from '@/shared/i18n';

// The player's last progress save lands first
const RELOAD_MS = 600;
const EASE = [0.32, 0.94, 0.6, 1] as const;
const FOCUSABLE = 'a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])';

function usePageLock() {
  // Measured before the lock below hides the scrollbar
  useLayoutEffect(() => {
    const html = document.documentElement;
    html.style.setProperty('--nf-scroll-gap', `${window.innerWidth - html.clientWidth}px`);
    return () => { html.style.removeProperty('--nf-scroll-gap'); };
  }, []);
  useScrollLock();
}

function TitleModal({ target }: { target: TitleRef }) {
  const t = useT();
  const key = titleKey(target);
  const present = useIsPresent();
  const profileId = useActiveProfile()?.id ?? null;
  const overlayRef = useRef<HTMLDivElement>(null);
  const dialogRef = useRef<HTMLDivElement>(null);
  const [player, setPlayer] = useState<{ request: PlayRequest; seasons: SeasonInfo[] } | null>(null);
  const [progressKey, setProgressKey] = useState(0);

  usePageLock();

  useEffect(() => {
    const before = document.activeElement as HTMLElement | null;
    return () => before?.focus?.({ preventScroll: true });
  }, []);

  // Another title opened from inside the modal starts at its top
  useEffect(() => {
    overlayRef.current?.scrollTo({ top: 0 });
    dialogRef.current?.focus({ preventScroll: true });
  }, [key]);

  // The player closes on its own Escape
  const playing = !!player;
  useEffect(() => {
    if (playing) return;
    const onKey = (e: KeyboardEvent) => {
      const dialog = dialogRef.current;
      if (e.key === 'Escape') closeTitle();
      if (e.key !== 'Tab' || !dialog) return;
      const items = Array.from(dialog.querySelectorAll<HTMLElement>(FOCUSABLE));
      const at = document.activeElement;
      const edge = e.shiftKey ? items[0] : items[items.length - 1];
      if (at !== edge && at !== dialog && dialog.contains(at)) return;
      if (at === dialog && !e.shiftKey) return;
      e.preventDefault();
      (e.shiftKey ? items[items.length - 1] : items[0])?.focus();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [playing]);

  // Runs when the player closes, also through the Back button
  useEffect(() => {
    if (!player || !profileId) return;
    return () => {
      setTimeout(() => {
        loadProgress(profileId, { force: true });
        setProgressKey(n => n + 1);
      }, RELOAD_MS);
    };
  }, [player, profileId]);

  const onPlay = useCallback((request: PlayRequest, seasons: SeasonInfo[]) => setPlayer({ request, seasons }), []);
  const closePlayer = useCallback(() => setPlayer(null), []);

  return (
    <>
      <motion.div
        ref={overlayRef}
        className="fixed inset-0 z-[80] overflow-x-hidden overflow-y-auto overscroll-contain bg-black/70"
        initial={{ opacity: 0 }}
        animate={{ opacity: 1 }}
        exit={{ opacity: 0 }}
        transition={{ duration: 0.2 }}
        onClick={e => { if (e.target === e.currentTarget) closeTitle(); }}
      >
        <motion.div
          ref={dialogRef}
          role="dialog"
          aria-modal="true"
          tabIndex={-1}
          inert={playing}
          className="relative mx-auto min-h-full w-full bg-[#181818] text-white shadow-[0_3px_10px_rgba(0,0,0,0.75)] outline-none sm:my-8 sm:min-h-0 sm:w-[min(max(850px,min(50vw,1100px)),calc(100%-4rem))] sm:rounded-md"
          initial={{ scale: 0.88 }}
          animate={{ scale: 1 }}
          exit={{ scale: 0.94 }}
          transition={{ duration: 0.4, ease: EASE }}
          style={{ transformOrigin: '50% 40vh' }}
        >
          <div className="pointer-events-none sticky top-0 z-30 h-0">
            <button
              type="button"
              onClick={closeTitle}
              aria-label={t('common.close')}
              className="pointer-events-auto absolute right-4 top-[calc(1rem+env(safe-area-inset-top))] flex h-9 w-9 items-center justify-center rounded-full bg-[#181818] text-white pointer-coarse:h-11 pointer-coarse:w-11"
            >
              <X className="h-6 w-6" />
            </button>
          </div>
          <TitleDetail key={key} target={target} playing={playing} progressKey={progressKey} onPlay={onPlay} />
        </motion.div>
      </motion.div>
      {!!player && present && (
        <TorrentStreamPlayer {...player.request} seasons={player.seasons.length > 0 ? player.seasons : undefined} onClose={closePlayer} />
      )}
    </>
  );
}

// Shows the title named in the URL over any page (see titleModal.ts)
export default function TitleModalHost() {
  const target = useOpenTitle();
  return (
    <MotionConfig reducedMotion="user">
      <AnimatePresence>{!!target && <TitleModal key="title-modal" target={target} />}</AnimatePresence>
    </MotionConfig>
  );
}
