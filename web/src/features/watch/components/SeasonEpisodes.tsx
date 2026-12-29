"use client";

import React, { useEffect, useRef, useState } from 'react';
import { Check, ChevronDown, Play } from 'lucide-react';
import { useFormat, useT } from '@/shared/i18n';
import { SectionExpander } from '@/features/catalog/components/DetailParts';
import DownloadButton from '@/features/downloads/components/DownloadButton';
import {
  EpisodeInfo,
  SeasonInfo,
  StreamProgress,
  cachedSeasonEpisodes,
  findProgress,
  getSeasonEpisodes,
  isFinished,
  progressPercent,
  isFutureDate,
  isPlaceholderEpisodeName,
} from '@/features/watch/api';

interface SeasonEpisodesProps {
  tmdbId: number;
  /** Name of the show */
  title: string;
  seasons: SeasonInfo[];
  /** The episode Play would start: its season is shown first and its row is highlighted */
  current?: { season: number; episode: number } | null;
  /** Saved entries of the show (getTitleProgress) */
  entries: StreamProgress[];
  /** Image used when an episode has no still */
  fallbackImage?: string;
  onPlay: (season: number, episode: EpisodeInfo, progress: StreamProgress | null) => void;
}

const COLLAPSED = 10;

// TMDB's own default names
const PLAIN_SEASON = /^(Season|Sezon) \d+$|^\d+\. Sezon$/i;

function useSeasonName() {
  const t = useT();
  return (s: SeasonInfo) => (s.name && !PLAIN_SEASON.test(s.name) ? s.name : t('detail.season', { n: s.season_number }));
}

function SeasonSelect({ seasons, value, watched, onChange }: {
  seasons: SeasonInfo[];
  value: number;
  /** Every episode of the season is finished */
  watched: (s: SeasonInfo) => boolean;
  onChange: (season: number) => void;
}) {
  const t = useT();
  const nameOf = useSeasonName();
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const selected = seasons.find(s => s.season_number === value) || seasons[0];

  useEffect(() => {
    if (!open) return;
    listRef.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus();
    const onDown = (e: PointerEvent) => { if (!rootRef.current?.contains(e.target as Node)) setOpen(false); };
    document.addEventListener('pointerdown', onDown);
    return () => document.removeEventListener('pointerdown', onDown);
  }, [open]);

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (!open) return;
    if (e.key === 'Escape') {
      // Closes the list only, not the modal around it
      e.stopPropagation();
      setOpen(false);
      rootRef.current?.querySelector('button')?.focus();
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const options = Array.from(listRef.current?.children || []) as HTMLElement[];
      const i = options.indexOf(document.activeElement as HTMLElement);
      options[(i + (e.key === 'ArrowDown' ? 1 : -1) + options.length) % options.length]?.focus();
    }
  };

  return (
    <div ref={rootRef} className="relative" onKeyDown={onKeyDown}>
      <button
        type="button"
        onClick={() => setOpen(!open)}
        aria-haspopup="listbox"
        aria-expanded={open}
        className="flex items-center gap-6 rounded border border-[#4d4d4d] bg-[#242424] px-4 py-2 text-base font-semibold text-white md:text-lg"
      >
        {nameOf(selected)}
        <ChevronDown className="h-5 w-5" />
      </button>
      {open && (
        <div
          ref={listRef}
          role="listbox"
          className="scrollbar-thin absolute right-0 top-full z-20 mt-0.5 max-h-80 min-w-full overflow-y-auto border border-[#4d4d4d] bg-[#242424] py-1.5"
        >
          {seasons.map(s => (
            <button
              key={s.season_number}
              type="button"
              role="option"
              aria-selected={s.season_number === value}
              onClick={() => { onChange(s.season_number); setOpen(false); }}
              className="flex w-full items-baseline gap-2 whitespace-nowrap px-4 py-2 text-left font-semibold text-white hover:bg-[#424242] focus:bg-[#424242] focus:outline-none"
            >
              {nameOf(s)}
              <span className="text-sm font-normal text-white/80">({t('detail.episodeCount', { count: s.episode_count })})</span>
              {watched(s) && <Check className="ml-auto h-4 w-4 shrink-0 self-center" aria-label={t('detail.watched')} />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

// Netflix-style season selector + episode list with per-episode progress
export default function SeasonEpisodes({ tmdbId, title, seasons, current, entries, fallbackImage, onPlay }: SeasonEpisodesProps) {
  const t = useT();
  const f = useFormat();
  const nameOf = useSeasonName();
  const [picked, setPicked] = useState<number | null>(null);
  const [expanded, setExpanded] = useState<boolean | null>(null);
  const season = picked ?? current?.season ?? seasons[0]?.season_number ?? 1;

  const info = seasons.find(s => s.season_number === season);
  const episodeCount = info?.episode_count ?? 0;
  const listKey = `${tmdbId}:${season}`;
  // Loaded lists are tagged with what they were loaded for; anything else is still loading
  const [loaded, setLoaded] = useState<{ key: string; episodes: EpisodeInfo[] } | null>(null);
  const episodes = loaded?.key === listKey ? loaded.episodes : null;

  useEffect(() => {
    if (episodeCount <= 0) return;
    let cancelled = false;
    cachedSeasonEpisodes(tmdbId, season)
      .then(eps => (eps.length > 0 ? eps : getSeasonEpisodes(tmdbId, { season_number: season, episode_count: episodeCount })))
      .then(eps => { if (!cancelled) setLoaded({ key: `${tmdbId}:${season}`, episodes: eps }); });
    return () => { cancelled = true; };
  }, [tmdbId, season, episodeCount]);

  if (seasons.length === 0) return null;

  // Newest first
  const lastWatched = entries[0];
  const seasonDone = (s: SeasonInfo) =>
    entries.filter(p => p.season === s.season_number && isFinished(p)).length >= s.episode_count;
  const currentEpisode = current?.season === season ? current.episode : 0;
  // The list opens far enough to show the current episode
  const isExpanded = expanded ?? currentEpisode > COLLAPSED;
  const visible = isExpanded ? episodes : episodes?.slice(0, COLLAPSED);
  const downloadOf = (ep: EpisodeInfo) => ({
    media_type: 'tv' as const, tmdb_id: tmdbId, title, season, episode: ep.episode_number, runtime: ep.runtime || undefined,
    episode_title: isPlaceholderEpisodeName(ep) ? undefined : ep.name, image_path: ep.still_path || undefined,
  });
  const released = (episodes || []).filter(ep => !isFutureDate(ep.air_date));

  return (
    <section>
      <div className="mb-4 flex items-center justify-between gap-4">
        <h2 className="text-2xl font-semibold text-white">{t('detail.episodes')}</h2>
        <div className="flex items-center gap-1 sm:gap-2">
          {released.length > 1 && <DownloadButton key={season} items={released.map(downloadOf)} label={t('downloads.downloadSeason')} align="right" />}
          {seasons.length > 1 ? (
            <SeasonSelect seasons={seasons} value={season} watched={seasonDone} onChange={s => { setPicked(s); setExpanded(null); }} />
          ) : (
            <span className="text-base text-white md:text-lg">{nameOf(seasons[0])}</span>
          )}
        </div>
      </div>

      {!visible && Array.from({ length: Math.min(episodeCount, 4) }, (_, i) => (
        <div key={i} className="flex items-center gap-4 border-b border-[#404040] px-2 py-4 sm:px-4 sm:py-5">
          <div className="ml-0 aspect-video w-28 shrink-0 animate-pulse rounded bg-[#2f2f2f] sm:ml-12 sm:w-[18%]" />
          <div className="h-4 w-1/3 animate-pulse rounded bg-[#2f2f2f]" />
        </div>
      ))}
      {visible?.map(ep => {
        const p = findProgress(entries, season, ep.episode_number);
        const pct = p ? progressPercent(p) : 0;
        const watched = !!p && isFinished(p);
        const minutesLeft = p && !watched && pct > 0 ? Math.max(1, Math.round((p.duration - p.position) / 60)) : 0;
        const img = ep.still_path ? `/tmdb-img/t/p/w300${ep.still_path}` : fallbackImage;
        // Not aired yet: dimmed, with its air date, and not playable
        const upcoming = isFutureDate(ep.air_date);
        const isCurrent = ep.episode_number === currentEpisode;
        const name = isPlaceholderEpisodeName(ep) ? t('detail.episode', { n: ep.episode_number }) : ep.name;
        return (
          <div
            key={ep.episode_number}
            className={`flex items-center border-b border-[#404040] ${isCurrent ? 'rounded bg-[#333]' : ''}`}
          >
            <button
              type="button"
              onClick={() => onPlay(season, ep, p)}
              disabled={upcoming}
              aria-current={isCurrent || undefined}
              className={`group flex min-w-0 flex-1 items-center gap-3 px-2 py-4 text-left focus-visible:-outline-offset-2 sm:gap-4 sm:px-4 sm:py-5 ${upcoming ? 'opacity-50' : ''}`}
            >
              <span className="hidden w-8 shrink-0 text-center text-2xl text-[#d2d2d2] sm:block">{ep.episode_number}</span>
              <div className="relative aspect-video w-28 shrink-0 overflow-hidden rounded bg-[#2f2f2f] sm:w-[18%]">
                {!!img && <img src={img} alt="" loading="lazy" className={`h-full w-full object-cover ${watched ? 'opacity-55' : ''}`} />}
                {watched && (
                  <span className="absolute right-1.5 top-1.5 flex h-5 w-5 items-center justify-center rounded-full bg-white text-black">
                    <Check className="h-3.5 w-3.5" strokeWidth={3} aria-label={t('detail.watched')} />
                  </span>
                )}
                {!upcoming && (
                  <span className="absolute inset-0 m-auto flex h-10 w-10 items-center justify-center rounded-full border border-white bg-black/50 opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100">
                    <Play className="h-5 w-5 translate-x-px fill-current text-white" />
                  </span>
                )}
                {pct > 0 && (
                  <span className="absolute inset-x-0 bottom-0 h-[3px] bg-[#5a5a5a]/80">
                    <span className="block h-full bg-[#E50914]" style={{ width: `${pct}%` }} />
                  </span>
                )}
              </div>
              <div className="min-w-0 flex-1">
                <div className="flex items-baseline justify-between gap-3">
                  <p className="text-sm font-semibold text-white sm:text-base">
                    <span className="sm:hidden">{ep.episode_number}. </span>{name}
                    {!!p && p === lastWatched && (
                      <span className="ml-2.5 inline-block whitespace-nowrap rounded-sm bg-[#E50914] px-1.5 py-0.5 align-middle text-xs font-bold leading-4">
                        {t('detail.lastWatched')}
                      </span>
                    )}
                  </p>
                  <span className="shrink-0 text-sm text-white sm:text-base">
                    {upcoming
                      ? t('availability.airsOn', { date: f.date(ep.air_date) })
                      : minutesLeft > 0
                        ? t('player.timeLeft', { time: f.duration(minutesLeft) })
                        : ep.runtime > 0 ? f.duration(ep.runtime) : ''}
                  </span>
                </div>
                {!!ep.overview && <p className="mt-1.5 line-clamp-2 text-sm leading-5 text-[#d2d2d2] sm:line-clamp-3">{ep.overview}</p>}
              </div>
            </button>
            {!upcoming && !!title && (
              <DownloadButton items={[downloadOf(ep)]} label={t('downloads.downloadEpisode', { n: ep.episode_number })} align="right" />
            )}
          </div>
        );
      })}
      {!!episodes && episodes.length > COLLAPSED && (
        <SectionExpander expanded={isExpanded} onToggle={() => setExpanded(!isExpanded)} />
      )}
    </section>
  );
}
