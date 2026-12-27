"use client";

import React, { useCallback, useEffect, useRef, useState } from 'react';
import { ChevronLeft, ChevronRight, X } from 'lucide-react';
import TorrentStreamPlayer from '@/features/watch/components/LazyTorrentStreamPlayer';
import { HoverPreview, useHoverPreview } from '@/features/catalog/components/TitleCard';
import { openTitle } from '@/features/catalog/titleModal';
import { formatRemaining } from '@/features/watch/components/WatchButton';
import { useActiveProfile } from '@/shared/lib/profile';
import { useFormat, useLocale, useT } from '@/shared/i18n';
import InstantChip from '@/shared/ui/InstantChip';
import {
  PlayRequest,
  StreamProgress,
  deleteProgress,
  episodeLabel,
  progressPercent,
  progressToRequest,
} from '@/features/watch/api';
import { loadProgress, removeProgressEntry, useProgressList } from '@/features/watch/progressStore';

interface ContinueWatchingRowProps {
  /** Overrides the default "Continue Watching for <profile>" heading */
  title?: string;
  className?: string;
}

// Netflix-style "Continue Watching" row for the active profile.
// Clicking a card opens the title; Play in its hover preview resumes it directly.
export default function ContinueWatchingRow({ title, className = '' }: ContinueWatchingRowProps) {
  const profile = useActiveProfile();
  const t = useT();
  const scrollRef = useRef<HTMLDivElement>(null);
  const [request, setRequest] = useState<PlayRequest | null>(null);
  const [canLeft, setCanLeft] = useState(false);
  const [canRight, setCanRight] = useState(false);

  const profileId = profile?.id ?? null;
  // Shared with the home cards (one request per page load)
  const items = useProgressList(profileId);

  const updateArrows = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    setCanLeft(el.scrollLeft > 4);
    setCanRight(el.scrollLeft + el.clientWidth < el.scrollWidth - 4);
  }, []);

  useEffect(() => {
    updateArrows();
    window.addEventListener('resize', updateArrows);
    return () => window.removeEventListener('resize', updateArrows);
  }, [items, updateArrows]);

  const scrollBy = (dir: 1 | -1) => {
    const el = scrollRef.current;
    if (el) el.scrollBy({ left: dir * el.clientWidth * 0.85, behavior: 'smooth' });
  };

  const remove = async (p: StreamProgress) => {
    if (!profileId) return;
    removeProgressEntry(profileId, p.media_type, p.tmdb_id);
    const ok = await deleteProgress(profileId, p.media_type, p.tmdb_id);
    if (!ok) loadProgress(profileId, { force: true });
  };

  const closePlayer = useCallback(() => {
    setRequest(null);
    // Give the final progress save a moment to land
    if (profileId) setTimeout(() => loadProgress(profileId, { force: true }), 600);
  }, [profileId]);

  // The player keeps one place in the tree: a row that appears or empties while it plays
  // must not remount it (a remount closes the player and releases the playing title)
  const player = request ? <TorrentStreamPlayer {...request} onClose={closePlayer} /> : null;
  if (!profileId || items.length === 0) return <>{null}{player}</>;

  return (
    <>
      <section className={`relative group/row ${className}`}>
        <h2 className="text-white font-bold text-lg md:text-[1.3rem] mb-2 px-4 md:px-12">
          {title || t('home.continueWatching', { name: profile?.name ?? '' })}
        </h2>

        <div className="relative">
          {canLeft && (
            <button
              onClick={() => scrollBy(-1)}
              className="absolute left-0 top-0 bottom-8 z-20 w-10 md:w-12 flex items-center justify-center bg-black/50 hover:bg-black/70 opacity-0 group-hover/row:opacity-100 transition-opacity"
              aria-label={t('common.scrollLeft')}
            >
              <ChevronLeft className="w-8 h-8 text-white" />
            </button>
          )}
          {canRight && (
            <button
              onClick={() => scrollBy(1)}
              className="absolute right-0 top-0 bottom-8 z-20 w-10 md:w-12 flex items-center justify-center bg-black/50 hover:bg-black/70 opacity-0 group-hover/row:opacity-100 transition-opacity"
              aria-label={t('common.scrollRight')}
            >
              <ChevronRight className="w-8 h-8 text-white" />
            </button>
          )}

          <div
            ref={scrollRef}
            onScroll={updateArrows}
            className="flex gap-2 overflow-x-auto overflow-y-visible px-4 md:px-12 py-3 scroll-smooth [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
          >
            {items.map(p => (
              <ContinueCard
                key={`${p.media_type}-${p.tmdb_id}`}
                p={p}
                onPlay={() => setRequest(progressToRequest(p))}
                onRemove={() => remove(p)}
              />
            ))}
          </div>
        </div>
      </section>
      {player}
    </>
  );
}

function ContinueCard({ p, onPlay, onRemove }: { p: StreamProgress; onPlay: () => void; onRemove: () => void }) {
  const t = useT();
  const locale = useLocale();
  const fmt = useFormat();
  const { anchorRef, anchorProps, preview } = useHoverPreview();

  const pct = progressPercent(p);
  const ep = p.media_type === 'tv' ? episodeLabel(p.season, p.episode, locale) : '';
  const line = [ep, p.episode_title].filter(Boolean).join(' · ');
  const img = p.backdrop_path || p.poster_path;
  const upcoming = p.next_air_date ? t('home.newEpisodeOn', { when: airDay(p.next_air_date, fmt.date) }) : '';
  const open = () => openTitle({ id: p.tmdb_id, mediaType: p.media_type, title: p.title, backdropPath: p.backdrop_path || undefined });

  return (
    <div className="group/card relative w-[220px] shrink-0 sm:w-[260px] md:w-[300px]">
      <button onClick={open} className="block w-full text-left">
        <div ref={anchorRef} {...anchorProps} className="relative aspect-video overflow-hidden rounded bg-[#2f2f2f]">
          {img ? (
            <RetryImage src={`/tmdb-img/t/p/w780${img}`} alt={p.title} className="h-full w-full object-cover" />
          ) : (
            <div className="flex h-full w-full items-center justify-center px-3 text-center text-sm text-[#b3b3b3]">{p.title}</div>
          )}
          {upcoming ? (
            <span className="absolute inset-x-0 bottom-0 bg-gradient-to-t from-black/90 to-transparent px-2.5 pb-1.5 pt-6 text-xs font-semibold text-white md:text-sm">
              {upcoming}
            </span>
          ) : (
            <>
              <InstantChip
                corner="left"
                item={{ type: p.media_type, tmdb_id: p.tmdb_id, title: p.title, season: p.season || undefined, episode: p.episode || undefined }}
              />
              <div className="absolute inset-x-0 bottom-0 h-[3px] bg-[#5a5a5a]/80">
                <div className="h-full bg-[#E50914]" style={{ width: `${pct}%` }} />
              </div>
            </>
          )}
        </div>
        <div className="pr-6 pt-2">
          <p className="truncate text-sm font-semibold text-white">{p.title}</p>
          {!!line && <p className="truncate text-xs text-[#b3b3b3]">{line}</p>}
        </div>
      </button>
      {/* Mouse users get it in the preview */}
      <button
        onClick={onRemove}
        className="absolute right-2 top-2 flex h-7 w-7 items-center justify-center rounded-full border border-white/40 bg-black/70 opacity-0 transition-opacity focus-visible:opacity-100 pointer-fine:pointer-events-none pointer-coarse:opacity-100"
        aria-label={`${t('home.removeFromRow')}: ${p.title}`}
      >
        <X className="h-4 w-4 text-white" />
      </button>

      {!!preview && (
        <HoverPreview
          state={preview}
          info={{
            title: p.title,
            image: img ? `/tmdb-img/t/p/w780${img}` : undefined,
            note: upcoming || (p.duration > 0 ? formatRemaining(p.position, p.duration, locale) : undefined),
            isTv: false,
            genres: [],
            line,
            progress: upcoming ? 0 : pct,
            rateItem: { id: p.tmdb_id, mediaType: p.media_type, title: p.title, posterPath: p.poster_path || undefined, backdropPath: p.backdrop_path || undefined },
            playable: !upcoming,
            resume: true,
            source: { type: p.media_type, title: p.title, tmdb_id: p.tmdb_id, season: p.season || undefined, episode: p.episode || undefined },
          }}
          onPlay={onPlay}
          onOpen={open}
          onRemove={onRemove}
        />
      )}
    </div>
  );
}

// A card image that tries again a few times (e.g. the server was restarting when the page loaded)
function RetryImage({ src, alt, className }: { src: string; alt: string; className: string }) {
  const [attempt, setAttempt] = useState(0);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  if (attempt > 3) return null;
  return (
    <img
      key={attempt}
      src={attempt ? `${src}?retry=${attempt}` : src}
      alt={alt}
      loading="lazy"
      className={className}
      onError={() => { timer.current = setTimeout(() => setAttempt(a => a + 1), 2000 * (attempt + 1)); }}
    />
  );
}

// "Wednesday" within the coming week, else "October 29" (YYYY-MM-DD read as a local day)
function airDay(day: string, format: (d: Date, opts: Intl.DateTimeFormatOptions) => string): string {
  const [y, m, d] = day.split('-').map(Number);
  const date = new Date(y, m - 1, d);
  const now = new Date();
  const days = Math.round((date.getTime() - new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()) / 86_400_000);
  return format(date, days > 0 && days < 7 ? { weekday: 'long' } : { month: 'long', day: 'numeric' });
}
