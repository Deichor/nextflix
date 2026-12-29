import React from 'react';
import { Download as DownloadIcon } from 'lucide-react';

const R = 10;
const LENGTH = 2 * Math.PI * R;

/** Arrow with a ring around it: turning while the source is searched, filling while the file is made. */
export default function DownloadProgress({ value, className = '' }: { value: number; className?: string }) {
  const searching = value <= 0;
  return (
    <span className={`relative inline-flex items-center justify-center ${className}`}>
      <svg viewBox="0 0 24 24" className={`absolute inset-0 h-full w-full -rotate-90 ${searching ? 'animate-spin' : ''}`} aria-hidden>
        <circle cx="12" cy="12" r={R} fill="none" stroke="currentColor" strokeWidth="2" className="opacity-25" />
        <circle
          cx="12" cy="12" r={R} fill="none" stroke="#E50914" strokeWidth="2" strokeLinecap="round"
          strokeDasharray={LENGTH} strokeDashoffset={LENGTH * (1 - (searching ? 0.25 : value))}
          className="transition-[stroke-dashoffset] duration-500"
        />
      </svg>
      <DownloadIcon className="h-1/2 w-1/2" aria-hidden />
    </span>
  );
}
