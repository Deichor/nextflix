"use client";

import React from 'react';
import { ArrowDownToLine, Film, RotateCcw, X } from 'lucide-react';
import { usePageTitle } from '@/shared/hooks/usePageTitle';
import { useNavigate } from '@/shared/navigation/useNavigate';
import { useFormat, useLocale, useT, type MessageKey } from '@/shared/i18n';
import NetflixPage, { EmptyState } from '@/features/shell/PageShell';
import BrowseHeader from '@/features/catalog/components/BrowseHeader';
import { openTitle } from '@/features/catalog/titleModal';
import { episodeLabel } from '@/features/watch/api';
import {
  type Download,
  type DownloadReason,
  isActive,
  removeDownload,
  retryDownload,
  saveFile,
  useDownloads,
} from '@/features/downloads/store';

const REASONS: Record<DownloadReason, MessageKey> = {
  offline: 'downloads.offline',
  not_out: 'downloads.notOut',
  not_found: 'downloads.notFound',
  full: 'downloads.full',
  error: 'downloads.failed',
};

const ICON_BUTTON = 'flex h-11 w-11 shrink-0 items-center justify-center rounded-full text-white/80 transition-colors hover:bg-white/10 hover:text-white';

function Row({ d }: { d: Download }) {
  const t = useT();
  const f = useFormat();
  const locale = useLocale();
  const size = d.size
    ? d.size >= 1e9
      ? `${f.number(d.size / 1e9, { maximumFractionDigits: 1 })} GB`
      : `${f.number(Math.max(1, d.size / 1e6), { maximumFractionDigits: 0 })} MB`
    : '';
  const status =
    d.state === 'ready' ? [d.quality, size].filter(Boolean).join(' · ')
    : d.state === 'failed' ? t(REASONS[d.reason ?? 'error'] ?? 'downloads.failed')
    : d.state === 'queued' ? t(d.reason === 'offline' ? 'downloads.offline' : d.reason === 'full' ? 'downloads.waitingSpace' : 'downloads.queued')
    : d.state === 'finding' ? t('downloads.finding')
    : f.number(d.progress, { style: 'percent' });

  return (
    <li className="flex items-center gap-3 border-b border-[#404040] py-4 sm:gap-4">
      <button
        type="button"
        onClick={() => openTitle({ id: d.tmdb_id, mediaType: d.media_type, title: d.title })}
        className="flex min-w-0 flex-1 items-center gap-3 text-left sm:gap-4"
      >
        <span className="relative flex aspect-video w-28 shrink-0 items-center justify-center overflow-hidden rounded bg-[#2f2f2f] sm:w-40">
          {d.image_path
            ? <img src={`/tmdb-img/t/p/w300${d.image_path}`} alt="" loading="lazy" className="h-full w-full object-cover" />
            : <Film className="h-5 w-5 text-[#8c8c8c]" aria-hidden />}
          {isActive(d) && d.progress > 0 && (
            <span className="absolute inset-x-0 bottom-0 h-[3px] bg-[#5a5a5a]/80">
              <span className="block h-full bg-[#E50914] transition-[width] duration-500" style={{ width: `${d.progress * 100}%` }} />
            </span>
          )}
        </span>
        <span className="min-w-0">
          <span className="block truncate font-semibold sm:text-lg">{d.title}</span>
          {d.media_type === 'tv' && (
            <span className="block truncate text-sm text-[#d2d2d2]">
              {episodeLabel(d.season, d.episode, locale)}{!!d.episode_title && ` ${d.episode_title}`}
            </span>
          )}
          <span className="mt-0.5 block text-sm text-[#b3b3b3]">{status}</span>
        </span>
      </button>
      {d.state === 'ready' && (
        <button type="button" onClick={() => void saveFile(d)} aria-label={t('downloads.save')} title={t('downloads.save')} className={ICON_BUTTON}>
          <ArrowDownToLine className="h-5 w-5" aria-hidden />
        </button>
      )}
      {d.state === 'failed' && (
        <button type="button" onClick={() => void retryDownload(d)} aria-label={t('common.retry')} title={t('common.retry')} className={ICON_BUTTON}>
          <RotateCcw className="h-5 w-5" aria-hidden />
        </button>
      )}
      <button
        type="button"
        onClick={() => void removeDownload(d.id)}
        aria-label={t(isActive(d) ? 'common.cancel' : 'common.delete')}
        title={t(isActive(d) ? 'common.cancel' : 'common.delete')}
        className={ICON_BUTTON}
      >
        <X className="h-5 w-5" aria-hidden />
      </button>
    </li>
  );
}

export default function DownloadsScreen() {
  const t = useT();
  usePageTitle(t('downloads.title'));
  const navigate = useNavigate();
  const items = useDownloads();

  return (
    <NetflixPage>
      <BrowseHeader title={t('downloads.title')} />
      <div className="px-4 pt-4 md:px-12">
        {items.length === 0 ? (
          <EmptyState
            title={t('downloads.empty')}
            action={
              <button
                onClick={() => navigate.push('/')}
                className="rounded bg-white px-6 py-2 text-sm font-bold text-black transition-colors hover:bg-white/80"
              >
                {t('notifications.browseTitles')}
              </button>
            }
          />
        ) : (
          <ul className="max-w-4xl">{items.map(d => <Row key={d.id} d={d} />)}</ul>
        )}
      </div>
    </NetflixPage>
  );
}
