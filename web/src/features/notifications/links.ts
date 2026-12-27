import type { TitleRef } from '@/features/catalog/titleModal';
import type { Notification } from '@/features/notifications/types';

const TV_TYPES = new Set(['tmdb_upcoming_tv', 'tmdb_now_airing_tv', 'new_episodes']);

export function notificationMediaType(n: Pick<Notification, 'type'>): 'movie' | 'tv' {
  return TV_TYPES.has(n.type) ? 'tv' : 'movie';
}

// The n-th TMDB title of a notification, or null when it has none
export function notificationTarget(n: Notification, index = 0): TitleRef | null {
  const id = n.tmdb_ids?.[index] ?? n.media_details?.[index]?.id;
  if (!id || id <= 0) return null;
  return { id, mediaType: notificationMediaType(n) };
}
