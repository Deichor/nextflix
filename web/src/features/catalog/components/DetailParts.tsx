"use client";

import React, { useState } from 'react';
import { ChevronDown, Play } from 'lucide-react';
import { useT } from '@/shared/i18n';
import { matchPercent, NfTitle } from '@/features/catalog/titles';
import { openTitle } from '@/features/catalog/titleModal';
import { FavoriteButton } from '@/features/favorites/components/RatingButtons';
import TmdbImage from '@/shared/ui/TmdbImage';

// Round Netflix icon button (mute, official site, ...)
export function RoundButton({
  onClick, title, children, className = '',
}: { onClick: () => void; title: string; children: React.ReactNode; className?: string }) {
  return (
    <button
      onClick={onClick}
      title={title}
      aria-label={title}
      className={`flex h-11 w-11 shrink-0 items-center justify-center rounded-full border-2 border-white/50 bg-[#2a2a2a]/60 text-white transition-colors hover:border-white hover:bg-white/10 ${className}`}
    >
      {children}
    </button>
  );
}

const ratable = (item: Pick<NfTitle, 'id' | 'mediaType' | 'title' | 'posterPath' | 'backdropPath'>) => ({
  id: item.id,
  mediaType: item.mediaType,
  title: item.title,
  posterPath: item.posterPath,
  backdropPath: item.backdropPath,
});

// "98% Match 2023 [4K] [HDR] 2h 10m" line (badges show the real source quality once known)
export function MetaLine({
  rating, year, extra, adult, badges = [], className = '',
}: { rating?: number; year?: number; extra?: string; adult?: boolean; badges?: string[]; className?: string }) {
  const t = useT();
  const match = matchPercent(rating);
  return (
    <div className={`flex flex-wrap items-center gap-x-2 gap-y-1 text-sm font-semibold md:text-base ${className}`}>
      {match !== null && <span className="text-[#46d369]">{t('detail.match', { n: match })}</span>}
      {!!year && <span className="text-[#bcbcbc]">{year}</span>}
      {!!adult && <span className="border border-white/40 px-1.5 text-xs text-white/90">18+</span>}
      {!!extra && <span className="text-[#bcbcbc]">{extra}</span>}
      {badges.map(b => (
        <span key={b} className="rounded-[3px] border border-white/40 px-1.5 text-[11px] leading-[1.35] text-white/90">{b}</span>
      ))}
    </div>
  );
}

// "Cast: ... / Genres: ..." lines
export function InfoLine({
  label, values, max = 4, onMore,
}: { label: string; values: string[]; max?: number; onMore?: () => void }) {
  const t = useT();
  if (values.length === 0) return null;
  return (
    <p className="text-sm leading-5">
      <span className="text-[#777]">{label}: </span>
      <span className="text-[#ddd]">{values.slice(0, max).join(', ')}</span>
      {values.length > max && !!onMore && (
        <span className="text-[#ddd]">
          , <button type="button" onClick={onMore} className="italic hover:underline">{t('detail.more')}</button>
        </span>
      )}
    </p>
  );
}

// Line with a round arrow under a shortened list; toggles the rest
export function SectionExpander({ expanded, onToggle }: { expanded: boolean; onToggle: () => void }) {
  const t = useT();
  const label = t(expanded ? 'detail.showLess' : 'detail.showMore');
  return (
    <div className={`relative flex h-12 justify-center border-b-2 border-[#404040] ${expanded ? '' : '-mt-12 bg-gradient-to-t from-[#181818] to-transparent'}`}>
      <button
        type="button"
        onClick={onToggle}
        title={label}
        aria-label={label}
        aria-expanded={expanded}
        className="absolute -bottom-[21px] flex h-10 w-10 items-center justify-center rounded-full border-2 border-white/50 bg-[#2a2a2a] text-white transition-colors hover:border-white"
      >
        <ChevronDown className={`h-6 w-6 transition-transform ${expanded ? 'rotate-180' : ''}`} />
      </button>
    </div>
  );
}

function MoreLikeThisCard({ item }: { item: NfTitle }) {
  const t = useT();
  const [failed, setFailed] = useState(false);
  const match = matchPercent(item.rating);
  const img = item.backdrop || item.poster;

  return (
    <div
      role="link"
      tabIndex={0}
      aria-label={item.title}
      onClick={() => openTitle(item)}
      onKeyDown={e => { if (e.key === 'Enter' && e.target === e.currentTarget) openTitle(item); }}
      className="group flex cursor-pointer flex-col rounded bg-[#2f2f2f]"
    >
      <div className="relative aspect-video overflow-hidden rounded-t bg-[#1f1f1f]">
        {img && !failed ? (
          <TmdbImage src={img} kind="backdrop" sizes="(min-width: 640px) 260px, 50vw" alt="" onError={() => setFailed(true)} />
        ) : null}
        <div className="absolute inset-x-0 bottom-0 bg-gradient-to-t from-black/85 to-transparent px-3 pb-2 pt-8">
          <p className="line-clamp-2 text-sm font-bold leading-tight text-white">{item.title}</p>
        </div>
        <button
          onClick={e => { e.stopPropagation(); openTitle(item, { play: true }); }}
          aria-label={`${t('player.play')}: ${item.title}`}
          className="absolute inset-0 m-auto flex h-11 w-11 items-center justify-center rounded-full border-2 border-white bg-black/50 text-white opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 pointer-coarse:hidden!"
        >
          <Play className="h-5 w-5 translate-x-px fill-current" />
        </button>
      </div>
      <div className="flex flex-1 flex-col p-3 sm:p-4">
        <div className="mb-3 flex items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-x-2 text-sm font-semibold">
            {match !== null && <span className="text-[#46d369]">{t('detail.match', { n: match })}</span>}
            {!!item.year && <span className="text-[#bcbcbc]">{item.year}</span>}
          </div>
          <div onClick={e => e.stopPropagation()}>
            <FavoriteButton item={ratable(item)} size="sm" />
          </div>
        </div>
        <p className="line-clamp-5 text-sm leading-5 text-[#d2d2d2]">{item.overview}</p>
      </div>
    </div>
  );
}

const MORE_COLLAPSED = 9;

export function MoreLikeThis({ items }: { items: NfTitle[] }) {
  const t = useT();
  const [expanded, setExpanded] = useState(false);
  if (items.length === 0) return null;
  return (
    <section>
      <h2 className="mb-5 text-2xl font-semibold text-white">{t('detail.moreLikeThis')}</h2>
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4">
        {(expanded ? items : items.slice(0, MORE_COLLAPSED)).map(item => <MoreLikeThisCard key={item.key} item={item} />)}
      </div>
      {items.length > MORE_COLLAPSED && <SectionExpander expanded={expanded} onToggle={() => setExpanded(!expanded)} />}
    </section>
  );
}
