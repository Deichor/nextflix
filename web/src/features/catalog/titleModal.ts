"use client";

import { useMemo } from 'react';
import { useSearchParams } from 'next/navigation';
import type { NfMediaType } from '@/features/catalog/titles';

// The open title is a query parameter of whatever page is showing (?title=tv-1399), so the page
// stays mounted under the modal, Back closes it and the link can be shared.
export const TITLE_PARAM = 'title';

export interface TitleRef {
  id: number;
  mediaType: NfMediaType;
}

/** What the caller already knows about the title, shown until its details arrive. */
export interface TitleSeed extends TitleRef {
  title?: string;
  backdropPath?: string;
}

let seed: TitleSeed | null = null;
let playKey: string | null = null;
let closing = false;

export const titleKey = (t: TitleRef) => `${t.mediaType}-${t.id}`;

function parseTitle(value: string | null | undefined): TitleRef | null {
  const m = value?.match(/^(movie|tv)-(\d+)$/);
  return m ? { mediaType: m[1] as NfMediaType, id: Number(m[2]) } : null;
}

// How many modal entries sit on top of the page in the history
const depth = (): number => Number(window.history.state?.nfTitleDepth) || 0;

/** Shows the title over the current page; `play` also starts it. */
export function openTitle(t: TitleSeed, opts: { play?: boolean } = {}): void {
  const key = titleKey(t);
  const url = new URL(window.location.href);
  if (url.searchParams.get(TITLE_PARAM) === key) return;
  seed = t;
  playKey = opts.play ? key : null;
  url.searchParams.set(TITLE_PARAM, key);
  window.history.pushState({ nfTitleDepth: depth() + 1 }, '', url);
}

/** Back to the page under the modal, however many titles were opened from inside it. */
export function closeTitle(): void {
  if (closing) return;
  const steps = depth();
  if (steps > 0) {
    // go() is asynchronous: a second click must not go back twice
    closing = true;
    window.addEventListener('popstate', () => { closing = false; }, { once: true });
    window.history.go(-steps);
    return;
  }
  const url = new URL(window.location.href);
  url.searchParams.delete(TITLE_PARAM);
  window.history.replaceState(null, '', url);
}

export function seedOf(t: TitleRef): TitleSeed | null {
  return seed && titleKey(seed) === titleKey(t) ? seed : null;
}

/** True once for a title opened with `play`. */
export function takePlayIntent(t: TitleRef): boolean {
  if (playKey !== titleKey(t)) return false;
  playKey = null;
  return true;
}

export function useOpenTitle(): TitleRef | null {
  const value = useSearchParams()?.get(TITLE_PARAM);
  return useMemo(() => parseTitle(value), [value]);
}
