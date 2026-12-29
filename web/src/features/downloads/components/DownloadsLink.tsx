"use client";

import React from 'react';
import { Download as DownloadIcon } from 'lucide-react';
import NavigationLink from '@/shared/navigation/NavigationLink';
import DownloadProgress from '@/features/downloads/components/DownloadProgress';
import { isActive, useDownloads } from '@/features/downloads/store';
import { useT } from '@/shared/i18n';

/** Top bar link to the Downloads page, there once something was downloaded. */
export default function DownloadsLink({ className = '' }: { className?: string }) {
  const t = useT();
  const items = useDownloads();
  if (items.length === 0) return null;
  const active = items.filter(isActive);
  const running = active.find(d => d.progress > 0);
  return (
    <NavigationLink href="/downloads" aria-label={t('downloads.title')} className={`${className} cursor-pointer text-white transition-colors hover:text-[#b3b3b3]`}>
      {active.length > 0
        ? <DownloadProgress value={running?.progress ?? 0} className="h-7 w-7" />
        : <DownloadIcon className="h-[22px] w-[22px] md:h-6 md:w-6" aria-hidden />}
    </NavigationLink>
  );
}
