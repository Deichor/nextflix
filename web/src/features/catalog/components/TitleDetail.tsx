"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { usePageTitle } from '@/shared/hooks/usePageTitle';
import InstantChip from '@/shared/ui/InstantChip';
import WatchButton, { formatRemaining, useAvailability } from '@/features/watch/components/WatchButton';
import SeasonEpisodes from '@/features/watch/components/SeasonEpisodes';
import CinemaRecordingButton from '@/features/watch/components/CinemaRecordingButton';
import { preloadPlayer } from '@/features/watch/components/LazyTorrentStreamPlayer';
import { useActiveProfile } from '@/shared/lib/profile';
import {
  type AvailabilityTarget,
  type EpisodeInfo,
  type PlayRequest,
  type ResolveParams,
  type SeasonInfo,
  type StreamMeta,
  type StreamProgress,
  cachedSeasonEpisodes,
  episodeLabel,
  findProgress,
  getTitleProgress,
  isFinished,
  isPlaceholderEpisodeName,
  normalizeSeasons,
  planTvPlay,
  prefetchResolve,
  progressPercent,
  progressToRequest,
  releaseTitle,
} from '@/features/watch/api';
import { useSourceQuality } from '@/features/watch/useSourceQuality';
import HeroTrailer from '@/features/catalog/components/HeroTrailer';
import { InfoLine, MetaLine, MoreLikeThis } from '@/features/catalog/components/DetailParts';
import { type TitleDetails, bestTrailer, fetchDetails, httpUrl } from '@/features/catalog/details';
import { type TitleRef, seedOf, takePlayIntent } from '@/features/catalog/titleModal';
import { type NfTitle, fetchLogo, fetchRelated, imageUrl } from '@/features/catalog/titles';
import RatingButtons from '@/features/favorites/components/RatingButtons';
import DownloadButton from '@/features/downloads/components/DownloadButton';
import { useFormat, useLocale, useT, intlLocale, type Locale } from '@/shared/i18n';
import TmdbImage from '@/shared/ui/TmdbImage';
import { releaseYear } from '@/shared/lib/year';

interface TitleDetailProps {
  target: TitleRef;
  /** The player is open over the modal: the trailer must not keep talking under it */
  playing: boolean;
  /** Changes after playback, to reload the saved progress */
  progressKey: number;
  onPlay: (request: PlayRequest, seasons: SeasonInfo[]) => void;
}

// Seconds a warmed source survives the viewer leaving the title
const LEAVE_GRACE_S = 60;
// Longer synopses are cut at the top and shown in full under About
const LONG_OVERVIEW = 420;
const HERO_SIZES = '(min-width: 1700px) 1100px, (min-width: 640px) 850px, 100vw';

function formatCurrency(locale: Locale, amount?: number) {
  if (!amount) return '';
  return new Intl.NumberFormat(intlLocale(locale), { style: 'currency', currency: 'USD', maximumFractionDigits: 0 }).format(amount);
}

// Content of the title modal: hero with Play / Resume, where the profile left off, episodes,
// similar titles and the credits
export default function TitleDetail({ target, playing, progressKey, onPlay }: TitleDetailProps) {
  const t = useT();
  const f = useFormat();
  const locale = useLocale();
  const { id, mediaType } = target;
  const isTv = mediaType === 'tv';
  const profileId = useActiveProfile()?.id ?? null;
  const aboutRef = useRef<HTMLElement>(null);

  const [seed] = useState(() => seedOf(target));
  const [details, setDetails] = useState<TitleDetails | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [logo, setLogo] = useState<string | null>(null);
  const [related, setRelated] = useState<NfTitle[]>([]);
  const [trailer, setTrailer] = useState<string | null>(null);
  const [entries, setEntries] = useState<StreamProgress[] | null>(null);
  const [episode, setEpisode] = useState<EpisodeInfo | null>(null);

  const title = details?.title || seed?.title || '';
  usePageTitle(title || t('detail.moreInfo'));

  useEffect(() => {
    let cancelled = false;
    fetchDetails(id, mediaType).then(d => {
      if (cancelled) return;
      setDetails(d);
      setFailed(!d);
      setTrailer(bestTrailer(d?.videos?.results));
    });
    return () => { cancelled = true; };
  }, [id, mediaType, attempt]);

  useEffect(() => {
    let cancelled = false;
    fetchLogo(id, mediaType).then(url => { if (!cancelled) setLogo(url); });
    fetchRelated(id, mediaType, 12).then(r => { if (!cancelled) setRelated(r.filter(x => x.id !== id)); });
    return () => { cancelled = true; };
  }, [id, mediaType]);

  useEffect(() => {
    if (!profileId) return;
    let cancelled = false;
    getTitleProgress(profileId, mediaType, id).then(list => { if (!cancelled) setEntries(list); });
    return () => { cancelled = true; };
  }, [profileId, mediaType, id, progressKey]);

  const seasons = useMemo(() => normalizeSeasons(isTv ? details?.seasons : null), [isTv, details]);

  // What Play starts: the saved position, the episode after a finished one, or the beginning
  const plan = useMemo(() => {
    if (!details || !entries) return null;
    if (!isTv) {
      const p = findProgress(entries);
      return { resume: p && !isFinished(p) ? p : null, episode: null, started: !!p };
    }
    const { resume, next } = planTvPlay(entries, seasons);
    const first = seasons[0] ? { season: seasons[0].season_number, episode: 1 } : null;
    return {
      resume,
      episode: resume ? { season: resume.season, episode: resume.episode } : next || first,
      started: !!resume || !!next,
    };
  }, [details, entries, isTv, seasons]);
  const season = plan?.episode?.season;
  const number = plan?.episode?.episode;

  // Name and synopsis of the episode the profile is at
  const started = !!plan?.started;
  useEffect(() => {
    if (!isTv || !started || !season) return;
    let cancelled = false;
    cachedSeasonEpisodes(id, season).then(eps => {
      if (!cancelled) setEpisode(eps.find(e => e.episode_number === number) || null);
    });
    return () => { cancelled = true; };
  }, [isTv, started, id, season, number]);

  // Opening a title is the intent to watch: warm up the source Play will use, unless it already
  // has a saved torrent. Leaving without playing releases it after a grace, in case the viewer
  // comes back; a new prefetch or Play cancels that on the server.
  const source = useMemo<ResolveParams | null>(() => {
    if (!details || !plan) return null;
    if (!isTv) {
      return { type: 'movie', title: details.title, tmdb_id: id, year: releaseYear(details.release_date), runtime: details.runtime || undefined };
    }
    return season && number ? { type: 'tv', title: details.title, tmdb_id: id, season, episode: number } : null;
  }, [details, plan, isTv, id, season, number]);
  const warmedRef = useRef<ResolveParams | null>(null);
  useEffect(() => {
    if (!source || !entries || findProgress(entries, source.season, source.episode)?.hash) return;
    const prev = warmedRef.current;
    if (prev && JSON.stringify(prev) !== JSON.stringify(source)) releaseTitle(prev, LEAVE_GRACE_S);
    warmedRef.current = source;
    prefetchResolve(source);
  }, [source, entries]);
  useEffect(() => {
    const leave = () => { if (warmedRef.current) releaseTitle(warmedRef.current, LEAVE_GRACE_S); };
    window.addEventListener('pagehide', leave);
    return () => {
      window.removeEventListener('pagehide', leave);
      leave();
      warmedRef.current = null;
    };
  }, []);

  const badges = useSourceQuality(source);
  const playTarget: AvailabilityTarget | null = source ? { media_type: mediaType, tmdb_id: id, season, episode: number } : null;
  const availability = useAvailability(playTarget);

  const buildMeta = useCallback((): StreamMeta => ({
    tmdb_id: id,
    media_type: mediaType,
    title: details?.title || '',
    poster_path: details?.poster_path || '',
    backdrop_path: details?.backdrop_path || '',
    year: releaseYear(details?.release_date),
    runtime: isTv ? undefined : details?.runtime || undefined,
    original_language: details?.original_language || undefined,
  }), [details, id, mediaType, isTv]);

  const play = useCallback((req: PlayRequest) => onPlay(req, seasons), [onPlay, seasons]);

  const watch = useCallback(() => {
    if (!plan) return;
    const meta = buildMeta();
    if (plan.resume?.hash) {
      const req = progressToRequest(plan.resume);
      play({ ...req, meta: { ...req.meta, ...meta, season: req.meta.season, episode: req.meta.episode, episode_title: req.meta.episode_title } });
      return;
    }
    if (isTv) play({ meta: { ...meta, season: season || 1, episode: number || 1, episode_title: plan.resume?.episode_title || undefined } });
    else play({ meta });
  }, [plan, buildMeta, isTv, season, number, play]);

  const watchEpisode = (s: number, ep: EpisodeInfo, progress: StreamProgress | null) => {
    const name = ep.name && !isPlaceholderEpisodeName(ep) ? ep.name : undefined;
    const meta = { ...buildMeta(), season: s, episode: ep.episode_number };
    if (progress?.hash) play({ ...progressToRequest(progress), meta: { ...meta, episode_title: progress.episode_title || name } });
    else play({ meta: { ...meta, episode_title: name } });
  };

  // Opened by a Play button: starts once the saved position is known
  useEffect(() => {
    if (plan && takePlayIntent(target)) watch();
  }, [plan, target, watch]);

  if (failed) {
    return (
      <div className="flex min-h-[60vh] flex-col items-center justify-center px-6 text-center">
        <p className="mb-6 text-lg">{t('detail.loadFailed')}</p>
        <button onClick={() => { setFailed(false); setAttempt(n => n + 1); }} className="rounded bg-white px-6 py-2 font-bold text-black hover:bg-white/80">
          {t('common.retry')}
        </button>
      </div>
    );
  }

  const year = releaseYear(details?.release_date);
  const cast = (details?.credits?.cast || []).map(p => p.name);
  const crew = details?.credits?.crew || [];
  const directors = crew.filter(p => p.job === 'Director').map(p => p.name);
  const writers = Array.from(new Set(crew.filter(p => ['Writer', 'Screenplay', 'Story', 'Novel'].includes(p.job || '')).map(p => p.name)));
  const creators = (details?.created_by || []).map(c => c.name);
  const genres = (details?.genres || []).map(g => g.name);
  const extra = isTv
    ? (details?.number_of_seasons ? t('detail.seasons', { count: details.number_of_seasons }) : '')
    : details?.runtime ? f.duration(details.runtime) : '';
  const backdrop = details?.backdrop_path || seed?.backdropPath;
  const homepage = httpUrl(details?.homepage);
  const resume = plan?.resume && plan.resume.position > 0 ? plan.resume : null;
  const at = episode && episode.season_number === season && episode.episode_number === number ? episode : null;

  return (
    <>
      <div className="relative">
        <div className="relative aspect-video overflow-hidden bg-[#2f2f2f] sm:rounded-t-md">
          {!!backdrop && <TmdbImage key={backdrop} src={backdrop} kind="billboard" sizes={HERO_SIZES} priority="high" className="object-top" />}
          {!!trailer && !playing && <HeroTrailer videoKey={trailer} onFail={() => setTrailer(null)} />}
          <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-[#181818] to-transparent to-50%" />
        </div>

        <div className="relative z-10 -mt-14 px-4 sm:absolute sm:bottom-[12%] sm:left-12 sm:mt-0 sm:w-[70%] sm:px-0">
          {logo ? (
            <img
              src={logo}
              alt={title}
              onError={() => setLogo(null)}
              className="mb-4 max-h-24 max-w-[60%] object-contain object-left drop-shadow-[0_2px_10px_rgba(0,0,0,0.6)] sm:mb-6 sm:max-h-36 sm:max-w-[57%]"
            />
          ) : (
            <h1 className="mb-4 text-3xl font-black leading-tight drop-shadow-[0_2px_8px_rgba(0,0,0,0.8)] sm:mb-6 sm:text-5xl">{title}</h1>
          )}

          {!!resume && (
            <div className="mb-4 flex items-center gap-3 text-sm font-semibold sm:text-base">
              <div className="h-[3px] flex-1 bg-[#5a5a5a] sm:max-w-60">
                <div className="h-full bg-[#E50914]" style={{ width: `${progressPercent(resume)}%` }} />
              </div>
              <span className="drop-shadow-[0_1px_3px_rgba(0,0,0,0.9)]">{formatRemaining(resume.position, resume.duration, locale)}</span>
            </div>
          )}

          <div className="flex items-center gap-2">
            {!!plan && (
              <WatchButton
                className="flex-1 sm:flex-none [&>button]:min-h-11 sm:[&>button]:text-base"
                onClick={watch}
                onPointerEnter={preloadPlayer}
                availability={availability}
                resume={!!resume}
              />
            )}
            {!!details && (
              <RatingButtons
                size="md"
                item={{ id, mediaType, title, posterPath: details.poster_path || undefined, backdropPath: details.backdrop_path || undefined }}
              />
            )}
            {!!details && !isTv && (!availability || availability.status === 'available' || availability.status === 'unknown') && (
              <DownloadButton
                circle
                label={t('downloads.download')}
                items={[{
                  media_type: 'movie', tmdb_id: id, title: details.title, year: releaseYear(details.release_date),
                  runtime: details.runtime || undefined, image_path: details.backdrop_path || undefined,
                }]}
              />
            )}
          </div>
        </div>
      </div>

      <div className="px-4 pb-10 pt-5 sm:px-12 sm:pb-12 sm:pt-4">
        {!!details && (
          <div className="grid gap-6 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)] sm:gap-8">
            <div>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <MetaLine rating={details.vote_average} year={year} extra={extra} adult={details.adult} badges={badges} />
                <InstantChip variant="label" className="text-sm font-semibold" item={source ? { type: mediaType, tmdb_id: id, title, year, season, episode: number } : null} />
              </div>
              {!isTv && availability?.status === 'in_theaters' && (
                <CinemaRecordingButton className="mt-4" onPlay={() => play({ meta: { ...buildMeta(), cinema: true } })} />
              )}
              {isTv && started && !!season && !!number && (
                <h2 className="mt-5 text-lg font-bold">
                  {episodeLabel(season, number, locale)}
                  {!!at && !isPlaceholderEpisodeName(at) && ` “${at.name}”`}
                </h2>
              )}
              <p className={`${isTv && started ? 'mt-2' : 'mt-5'} line-clamp-6 text-sm leading-6 text-white sm:text-base`}>
                {at?.overview || details.overview || t('detail.noDescription')}
              </p>
            </div>
            <div className="space-y-2.5 sm:pt-0.5">
              <InfoLine label={t('detail.cast')} values={cast} max={3} onMore={() => aboutRef.current?.scrollIntoView({ behavior: 'smooth' })} />
              <InfoLine label={t('detail.genres')} values={genres} />
            </div>
          </div>
        )}

        {seasons.length > 0 && !!plan && (
          <div className="mt-10 sm:mt-12">
            <SeasonEpisodes
              tmdbId={id}
              title={details?.title || ''}
              seasons={seasons}
              current={plan.episode}
              entries={entries || []}
              fallbackImage={imageUrl(details?.backdrop_path, 'w300')}
              onPlay={watchEpisode}
            />
          </div>
        )}

        {related.length > 0 && (
          <div className="mt-12">
            <MoreLikeThis items={related} />
          </div>
        )}

        {!!details && (
          <section ref={aboutRef} className="mt-12">
            <h2 className="mb-4 text-2xl">
              {t.rich('detail.about', { title: <span key="t" className="font-semibold">{title}</span> })}
            </h2>
            {!!details.overview && (!!at?.overview || details.overview.length > LONG_OVERVIEW) && (
              <p className="mb-5 text-sm leading-6 text-white">{details.overview}</p>
            )}
            <div className="space-y-2">
              {isTv ? <InfoLine label={t('detail.creators')} values={creators} max={10} /> : <InfoLine label={t('detail.director')} values={directors} max={10} />}
              <InfoLine label={t('detail.cast')} values={cast} max={15} />
              <InfoLine label={t('detail.writer')} values={writers} max={8} />
              <InfoLine label={t('detail.genres')} values={genres} max={10} />
              <InfoLine label={t('detail.network')} values={(details.networks || []).map(n => n.name)} />
              <InfoLine label={t(isTv ? 'detail.firstAired' : 'detail.release')} values={details.release_date ? [f.date(details.release_date)] : []} />
              <InfoLine label={t('detail.country')} values={(details.production_countries || []).map(c => c.name)} max={3} />
              <InfoLine label={t('detail.language')} values={(details.spoken_languages || []).map(l => l.english_name || l.name)} max={3} />
              {!!details.status && <InfoLine label={t('detail.status')} values={[details.status]} />}
              {!isTv && !!details.budget && <InfoLine label={t('detail.budget')} values={[formatCurrency(locale, details.budget)]} />}
              {!isTv && !!details.revenue && <InfoLine label={t('detail.boxOffice')} values={[formatCurrency(locale, details.revenue)]} />}
              {!!homepage && (
                <a href={homepage} target="_blank" rel="noopener noreferrer" className="inline-block text-sm text-[#ddd] underline hover:text-white">
                  {t('detail.officialSite')}
                </a>
              )}
            </div>
          </section>
        )}
      </div>
    </>
  );
}
