import { getJson, type NfMediaType } from '@/features/catalog/titles';

export interface Person {
  id: number;
  name: string;
  job?: string;
}

export interface VideoItem {
  key: string;
  site: string;
  type: string;
  official: boolean;
}

// Movie and TV details mapped to one shape (TV name/first_air_date -> title/release_date)
export interface TitleDetails {
  id: number;
  media_type: NfMediaType;
  title: string;
  overview: string;
  release_date: string;
  poster_path: string;
  backdrop_path: string;
  vote_average: number;
  genres?: { id: number; name: string }[];
  production_countries?: { iso_3166_1: string; name: string }[];
  spoken_languages?: { iso_639_1: string; name: string; english_name?: string }[];
  original_language?: string;
  status?: string;
  adult?: boolean;
  homepage?: string;
  videos?: { results: VideoItem[] };
  credits?: { cast: Person[]; crew: Person[] };
  runtime?: number;
  budget?: number;
  revenue?: number;
  number_of_episodes?: number;
  number_of_seasons?: number;
  networks?: { id: number; name: string }[];
  created_by?: { id: number; name: string }[];
  seasons?: unknown[];
}

function toDetails(res: any): TitleDetails {
  // Older backends returned the movie object directly
  const d = res?.media_type && res?.data ? res.data : res;
  return res?.media_type === 'tv'
    ? { ...d, media_type: 'tv', title: d.name, release_date: d.first_air_date }
    : { ...d, media_type: 'movie' };
}

export async function fetchDetails(id: number, type: NfMediaType): Promise<TitleDetails | null> {
  const res = await getJson<any>(`/api/tmdb-movie/${id}?type=${type}`);
  return res ? toDetails(res) : null;
}

/** TMDB data is external: only plain http(s) links are rendered (no javascript: or data: URLs). */
export function httpUrl(raw?: string): string | null {
  if (!raw) return null;
  try {
    const url = new URL(raw);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : null;
  } catch {
    return null;
  }
}

export function bestTrailer(videos: VideoItem[] = []): string | null {
  const yt = videos.filter(v => v.site === 'YouTube');
  const pick =
    yt.find(v => v.official && v.type === 'Trailer') ||
    yt.find(v => v.type === 'Trailer') ||
    yt.find(v => v.type === 'Teaser') ||
    yt[0];
  return pick?.key || null;
}
