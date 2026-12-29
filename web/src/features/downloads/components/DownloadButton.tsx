"use client";

import React, { useEffect, useRef, useState } from 'react';
import { ArrowDownToLine, Check, RotateCcw } from 'lucide-react';
import { useNavigate } from '@/shared/navigation/useNavigate';
import { useT } from '@/shared/i18n';
import DownloadProgress from '@/features/downloads/components/DownloadProgress';
import {
  type DownloadItem,
  type DownloadQuality,
  downloadQualities,
  findDownload,
  isActive,
  requestDownload,
  useDownloads,
} from '@/features/downloads/store';

interface DownloadButtonProps {
  /** One movie or episode, or the episodes of a season */
  items: DownloadItem[];
  label: string;
  /** Round with a border, like the rating buttons; without it only the icon (episode rows) */
  circle?: boolean;
  align?: 'left' | 'right';
}

const CIRCLE = 'border-2 border-white/50 bg-[#2a2a2a]/60 hover:border-white hover:bg-white/10 focus-visible:border-white focus-visible:outline-none';

/** Asks for the quality, then shows how far the file is; a finished or running one leads to the Downloads page. */
export default function DownloadButton({ items, label, circle, align = 'left' }: DownloadButtonProps) {
  const t = useT();
  const navigate = useNavigate();
  const all = useDownloads();
  const [open, setOpen] = useState(false);
  const [failed, setFailed] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);

  const found = items.map(i => findDownload(all, i));
  const known = found.every(d => !!d && d.state !== 'failed');
  const active = found.filter(d => !!d && isActive(d));
  const running = known && active.length > 0;
  const progress = found.reduce((sum, d) => sum + (d?.state === 'ready' ? 1 : d?.progress ?? 0), 0) / Math.max(1, items.length);

  useEffect(() => {
    if (!open) return;
    rootRef.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus({ preventScroll: true });
    const onDown = (e: PointerEvent) => { if (!rootRef.current?.contains(e.target as Node)) setOpen(false); };
    document.addEventListener('pointerdown', onDown, true);
    return () => document.removeEventListener('pointerdown', onDown, true);
  }, [open]);

  const pick = async (quality: DownloadQuality) => {
    setOpen(false);
    buttonRef.current?.focus({ preventScroll: true });
    // Episodes that are there already stay as they are
    const missing = items.filter((_, i) => !found[i] || found[i]?.state === 'failed');
    setFailed(!(await requestDownload(missing, quality)));
  };

  const onMenuKey = (e: React.KeyboardEvent) => {
    if (!open) return;
    if (e.key === 'Escape') {
      // Closes the menu only, not the modal around it
      e.stopPropagation();
      setOpen(false);
      buttonRef.current?.focus();
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const options = Array.from(rootRef.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') || []);
      const i = options.indexOf(document.activeElement as HTMLElement);
      options[(i + (e.key === 'ArrowDown' ? 1 : -1) + options.length) % options.length]?.focus();
    }
  };

  const name = running ? `${label}, ${t('downloads.running')}` : known ? `${label}, ${t('downloads.ready')}` : label;
  const Icon = failed || found.some(d => d?.state === 'failed') ? RotateCcw : known ? Check : ArrowDownToLine;

  return (
    <div ref={rootRef} className="relative shrink-0" onKeyDown={onMenuKey}>
      <button
        ref={buttonRef}
        type="button"
        aria-label={name}
        title={name}
        aria-haspopup={known ? undefined : 'menu'}
        aria-expanded={known ? undefined : open}
        onClick={() => (known ? navigate.push('/downloads') : setOpen(o => !o))}
        className={`flex h-11 w-11 items-center justify-center rounded-full text-white transition-colors ${circle ? CIRCLE : 'text-white/80 hover:text-white'}`}
      >
        {running ? <DownloadProgress value={progress} className="h-7 w-7" /> : <Icon className="h-5 w-5" aria-hidden />}
      </button>
      {open && (
        <div
          role="menu"
          aria-label={label}
          className={`absolute top-full z-30 mt-1 min-w-36 border border-[#4d4d4d] bg-[#242424] py-1.5 shadow-2xl ${align === 'right' ? 'right-0' : 'right-0 md:left-0 md:right-auto'}`}
        >
          <p className="whitespace-nowrap px-4 pb-1 pt-0.5 text-xs text-[#b3b3b3]">{label}</p>
          {downloadQualities().map(q => (
            <button
              key={q.value}
              type="button"
              role="menuitem"
              onClick={() => pick(q.value)}
              className="block w-full px-4 py-2 text-left font-semibold text-white hover:bg-[#424242] focus:bg-[#424242] focus:outline-none pointer-coarse:min-h-11"
            >
              {q.label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
