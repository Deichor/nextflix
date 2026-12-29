"use client";

import { useEffect, useSyncExternalStore } from 'react';
import { getApiUrl } from '@/shared/lib/api';
import { getActiveProfileId, profileHeaders, PROFILE_EVENT } from '@/shared/lib/profile';
import { playbackCaps, screenQualityCap } from '@/features/watch/api';
import { normLang } from '@/features/watch/lang';
import { readPrefs } from '@/features/settings/playerPrefs';

// The server turns a title into one MP4 file; the browser then downloads that file like any other.

export type DownloadState = 'queued' | 'finding' | 'preparing' | 'ready' | 'failed';
export type DownloadReason = 'offline' | 'not_out' | 'not_found' | 'full' | 'error';

export interface Download {
  id: string;
  media_type: 'movie' | 'tv';
  tmdb_id: number;
  season: number;
  episode: number;
  title: string;
  episode_title: string;
  year: number;
  image_path: string;
  max_quality: number;
  /** The file may need these from the device */
  hevc: boolean;
  hdr: boolean;
  state: DownloadState;
  reason?: DownloadReason;
  quality?: string;
  size?: number;
  saved_at?: string;
  /** 0..1 while preparing */
  progress: number;
}

export interface DownloadItem {
  media_type: 'movie' | 'tv';
  tmdb_id: number;
  title: string;
  year?: number;
  runtime?: number;
  season?: number;
  episode?: number;
  episode_title?: string;
  image_path?: string;
}

/** Highest resolution of the file; 0 = the best there is (4K) */
export type DownloadQuality = 0 | 1080 | 720;

const POLL_MS = 2000;
// Files this browser asked for and has not saved yet: saved by themselves once they are ready
const WAITING_KEY = 'hfx-downloads-waiting';

const EMPTY: Download[] = [];
let items: Download[] = EMPTY;
let owner: number | null = null;
let timer: number | undefined;
let loading: Promise<void> | null = null;
let loadedAt = 0;
const listeners = new Set<() => void>();

export const isActive = (d: Download) => d.state !== 'ready' && d.state !== 'failed';

function set(next: Download[]) {
  items = next;
  listeners.forEach(fn => fn());
}

function readWaiting(): string[] {
  try {
    const v = JSON.parse(window.localStorage.getItem(WAITING_KEY) || '[]');
    return Array.isArray(v) ? v : [];
  } catch {
    return [];
  }
}

function writeWaiting(ids: string[]) {
  try {
    window.localStorage.setItem(WAITING_KEY, JSON.stringify(ids));
  } catch {
    /* storage unavailable: the file is saved from the Downloads page */
  }
}

function saveWaiting() {
  const waiting = readWaiting();
  // One per poll: browsers drop a second download started in the same moment
  const next = items.find(d => d.state === 'ready' && waiting.includes(d.id));
  if (!next) return;
  // Taken off first, so another tab does not save it too
  writeWaiting(waiting.filter(id => id !== next.id));
  openFile(next);
}

/** Saves a file that is still on the server; opening a deleted one would leave the app. */
export async function saveFile(d: Download): Promise<void> {
  writeWaiting(readWaiting().filter(id => id !== d.id));
  const asked = Date.now();
  await refreshDownloads();
  if (loadedAt >= asked && items.some(x => x.id === d.id && x.state === 'ready')) openFile(d);
}

/** Hands the file to the browser's own download manager. */
function openFile(d: Download) {
  const a = document.createElement('a');
  a.href = `${getApiUrl()}/api/downloads/${d.id}/file`;
  a.download = '';
  document.body.appendChild(a);
  a.click();
  a.remove();
}

function schedule() {
  window.clearTimeout(timer);
  timer = undefined;
  if (listeners.size === 0) return;
  const waiting = readWaiting();
  if (items.some(d => isActive(d) || (d.state === 'ready' && waiting.includes(d.id)))) {
    timer = window.setTimeout(() => void refreshDownloads(), POLL_MS);
  }
}

export function refreshDownloads(): Promise<void> {
  const profile = getActiveProfileId();
  if (profile !== owner) {
    owner = profile;
    loading = null;
    set(EMPTY);
  }
  if (!profile) return Promise.resolve();
  if (loading) return loading;
  const req: Promise<void> = fetch(`${getApiUrl()}/api/downloads?profile_id=${profile}`, { cache: 'no-store' })
    .then(res => (res.ok ? res.json() : null))
    .then(data => {
      // An answer that a newer request replaced does not know the latest changes
      if (loading !== req || owner !== profile || !Array.isArray(data?.items)) return;
      loadedAt = Date.now();
      set(data.items);
      saveWaiting();
    })
    .catch(() => { /* asked again while something is being prepared */ })
    .finally(() => {
      if (loading !== req) return;
      loading = null;
      schedule();
    });
  loading = req;
  return req;
}

// The server takes this many titles at once
const CHUNK = 60;

export async function requestDownload(list: DownloadItem[], quality: DownloadQuality): Promise<boolean> {
  for (let i = 0; i < list.length; i += CHUNK) {
    if (!(await requestChunk(list.slice(i, i + CHUNK), quality))) return false;
  }
  return true;
}

async function requestChunk(list: DownloadItem[], quality: DownloadQuality): Promise<boolean> {
  const caps = playbackCaps();
  const prefs = readPrefs(getActiveProfileId());
  try {
    const res = await fetch(`${getApiUrl()}/api/downloads`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...profileHeaders() },
      body: JSON.stringify({
        items: list,
        max_quality: quality,
        hevc: caps.hevc,
        hdr: caps.hdr,
        audio_lang: prefs.audioLang || '',
        sub_lang: prefs.sub === 'off' ? 'off' : normLang(prefs.sub?.lang),
      }),
    });
    if (!res.ok) return false;
    const added: Download[] = (await res.json()).items || [];
    writeWaiting([...new Set([...readWaiting(), ...added.map(d => d.id)])]);
    loading = null; // an older list request does not know the new ones
    await refreshDownloads();
    return true;
  } catch {
    return false;
  }
}

export async function removeDownload(id: string): Promise<void> {
  writeWaiting(readWaiting().filter(x => x !== id));
  set(items.filter(d => d.id !== id));
  loading = null; // its answer would bring the row back
  await fetch(`${getApiUrl()}/api/downloads/${id}`, { method: 'DELETE' }).catch(() => {});
  loading = null;
  await refreshDownloads();
}

export async function retryDownload(d: Download): Promise<void> {
  writeWaiting([...new Set([...readWaiting(), d.id])]);
  await fetch(`${getApiUrl()}/api/downloads/${d.id}/retry`, { method: 'POST' }).catch(() => {});
  loading = null;
  await refreshDownloads();
}

/** The qualities offered on this device, best first. */
export function downloadQualities(): { value: DownloadQuality; label: string }[] {
  const all: { value: DownloadQuality; label: string }[] = [{ value: 1080, label: '1080p' }, { value: 720, label: '720p' }];
  return playbackCaps().hevc && !screenQualityCap() ? [{ value: 0, label: '4K' }, ...all] : all;
}

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
    if (listeners.size === 0) {
      window.clearTimeout(timer);
      timer = undefined;
    }
  };
}

export function useDownloads(): Download[] {
  const list = useSyncExternalStore(subscribe, () => items, () => EMPTY);
  useEffect(() => {
    const reload = () => { void refreshDownloads(); };
    // A phone stops the page's timers while it is locked
    const onShow = () => { if (document.visibilityState === 'visible') reload(); };
    // Every episode row uses this: rows that appear together share one request
    if (getActiveProfileId() !== owner || Date.now() - loadedAt > POLL_MS) reload();
    else schedule(); // the timer ended with the last page
    window.addEventListener(PROFILE_EVENT, reload);
    document.addEventListener('visibilitychange', onShow);
    return () => {
      window.removeEventListener(PROFILE_EVENT, reload);
      document.removeEventListener('visibilitychange', onShow);
    };
  }, []);
  return list;
}

/** The newest download of a movie or episode that this device can play. */
export function findDownload(list: Download[], item: Pick<DownloadItem, 'media_type' | 'tmdb_id' | 'season' | 'episode'>): Download | null {
  const caps = playbackCaps();
  return list.findLast(d => (caps.hevc || !d.hevc) && (caps.hdr || !d.hdr) && d.media_type === item.media_type && d.tmdb_id === item.tmdb_id &&
    d.season === (item.season ?? 0) && d.episode === (item.episode ?? 0)) ?? null;
}
