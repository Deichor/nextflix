import { useCallback, useEffect, useMemo, useRef, useState, type ReactElement, type WheelEvent } from 'react';
import { CalendarClock, Check, Clapperboard, GalleryVerticalEnd, Heart, LayoutGrid, Play, ThumbsDown, ThumbsUp } from 'lucide-react';
import DoubleThumbsUp from '../components/DoubleThumbsUp';
import { CardImage } from '../components/Row';
import Spinner from '../components/Spinner';
import { img, invalidate, scoped } from '../lib/http';
import { useI18n, type MessageKey } from '../lib/i18n';
import { getProfileId } from '../lib/profile';
import { useQuery } from '../lib/useQuery';
import { direction, isBack, type Direction } from '../lib/webos';
import { useEntry, useEntryState, useFocusRestore, useRouter } from '../nav/router';
import { usePlayer } from '../nav/player';
import { focusById, focusDefault, move, pushKeyHandler } from '../nav/spatial';
import {
  details, isPlaceholderEpisodeName, loadSeasonEpisodes, matchPercent, placeholderEpisodes, related, titleLogo, yearOf,
  type Details, type EpisodeInfo, type MediaType,
} from '../lib/catalog';
import {
  episodeLabel, findProgress, getAvailability, getRating, isFinished, nextEpisodeOf, prefetchResolve, progressPercent,
  progressToRequest, putRating, releaseTitle, titleProgress, unavailableLabel,
  type Availability, type PlayRequest, type Rating, type RatingValue, type ResolveParams, type StreamMeta, type StreamProgress,
} from '../lib/stream';

// Seconds a warmed source survives leaving the page (web: LEAVE_GRACE_S)
const LEAVE_GRACE_S = 60;

interface Props {
  id: number;
  type: MediaType;
  autoplay?: boolean;
}

function metaOf(d: Details): StreamMeta {
  return {
    tmdb_id: d.id,
    media_type: d.type,
    title: d.title,
    poster_path: d.poster,
    backdrop_path: d.backdrop,
    year: yearOf(d.date),
    runtime: d.type === 'movie' ? d.runtime || undefined : undefined,
    original_language: d.originalLanguage,
  };
}

// The page itself, and the two lists its menu opens over the same background (as on Netflix's TV app)
type View = 'main' | 'episodes' | 'related';

/** Up / Down on the first / last element of a list: stays there instead of jumping to the list beside it. */
function atEdge(dir: Direction | null): boolean {
  if (dir !== 'up' && dir !== 'down') return false;
  const cur = document.activeElement;
  const group = cur && cur.closest('[data-nav-group]');
  if (!group) return false;
  const list = group.querySelectorAll('[data-nav]');
  return list[dir === 'down' ? list.length - 1 : 0] === cur;
}

const minutesLeft = (p: { position: number; duration: number }) => Math.max(1, Math.round((p.duration - p.position) / 60));

const isFuture = (date?: string) => !!date && new Date(`${date}T00:00:00`).getTime() > Date.now();

export default function DetailScreen({ id, type, autoplay }: Props) {
  const i18n = useI18n();
  const { t, locale } = i18n;
  const router = useRouter();
  const player = usePlayer();
  const entry = useEntry();
  const pid = getProfileId() ?? 0;
  const [progressReload, setProgressReload] = useState(0);

  const [detReload, setDetReload] = useState(0);
  const det = useQuery(scoped(`detail-${type}-${id}`), () => details(id, type), undefined, detReload);
  const d = det.data;
  const logo = useQuery(d ? scoped(`logo-${type}-${id}`) : null, () => titleLogo(id, type, locale));
  const rel = useQuery(d ? scoped(`related-${type}-${id}`) : null, () => related(id, type, yearOf(d?.date)));
  const progress = useQuery(d ? scoped(`progress-${type}-${id}`) : null, () => titleProgress(pid, type, id), 0, progressReload);
  const entries = progress.data;
  const progressReady = !!entries || progress.failed;

  // ---- What Play starts: resume, the episode after a finished one, or the beginning ----
  const plan = useMemo(() => {
    if (!d || !progressReady) return null;
    const list = entries || [];
    if (d.type === 'movie') {
      const p = findProgress(list);
      return { resume: p && !isFinished(p) && p.position > 0 ? p : null, ep: null as null | { season: number; episode: number }, saved: !!p?.hash };
    }
    const latest = list[0] || null;
    let resume: StreamProgress | null = null;
    let next: { season: number; episode: number } | null = null;
    if (latest && isFinished(latest)) next = nextEpisodeOf(d.seasons, latest.season, latest.episode);
    else if (latest) resume = latest;
    const ep = resume ? { season: resume.season, episode: resume.episode } : next || (d.seasons[0] ? { season: d.seasons[0].season_number, episode: 1 } : null);
    return { resume, ep, saved: !!(ep && findProgress(list, ep.season, ep.episode)?.hash) };
  }, [d, entries, progressReady]);

  // ---- Warm-up on open (the intent to watch), released after a grace when the page is left ----
  const warmed = useRef<ResolveParams | null>(null);
  useEffect(() => {
    if (!d || !plan) return;
    const target: ResolveParams | null = d.type === 'movie'
      ? { type: 'movie', title: d.title, tmdb_id: d.id, year: yearOf(d.date), runtime: d.runtime || undefined }
      : plan.ep ? { type: 'tv', title: d.title, tmdb_id: d.id, season: plan.ep.season, episode: plan.ep.episode } : null;
    if (!target || plan.saved) return;
    const prev = warmed.current;
    if (prev && JSON.stringify(prev) === JSON.stringify(target)) return;
    if (prev) releaseTitle(prev, LEAVE_GRACE_S);
    warmed.current = target;
    prefetchResolve(target);
  }, [d, plan]);
  useEffect(() => () => { if (warmed.current) releaseTitle(warmed.current, LEAVE_GRACE_S); }, []);

  // ---- Availability of what Play starts ----
  const [availability, setAvailability] = useState<Availability | null>(null);
  const availKey = d && plan ? `${d.type}-${d.id}-${plan.ep?.season ?? 0}-${plan.ep?.episode ?? 0}` : '';
  useEffect(() => {
    if (!d || !plan) return;
    let cancelled = false;
    getAvailability(d.type, d.id, plan.ep?.season, plan.ep?.episode).then(a => { if (!cancelled) setAvailability(a); });
    return () => { cancelled = true; };
    // availKey identifies the target
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [availKey]);
  const unavailable = unavailableLabel(availability, locale, i18n.date);

  // ---- Rating and favorite ----
  const [rating, setRating] = useState<Rating>({ rating: null, favorite: false });
  useEffect(() => {
    if (!pid) return;
    let cancelled = false;
    getRating(pid, type, id).then(r => { if (!cancelled) setRating(r); });
    return () => { cancelled = true; };
  }, [pid, type, id]);

  const saveRating = (patch: Partial<Rating>) => {
    if (!d || !pid) return;
    const before = rating;
    setRating({ ...rating, ...patch });
    putRating(pid, { type: d.type, id: d.id, title: d.title, poster: d.poster, backdrop: d.backdrop }, patch).then(r => {
      if (r) setRating(r);
      else setRating(before);
      invalidate('|favs');
      invalidate('|recs');
    });
  };
  const rate = (value: RatingValue) => saveRating({ rating: rating.rating === value ? null : value });

  // ---- Playback ----
  const afterPlay = useCallback(() => {
    invalidate('|cw');
    invalidate('|recs');
    setProgressReload(n => n + 1);
  }, []);

  const open = useCallback((req: PlayRequest) => {
    warmed.current = null;
    player.open({ ...req, seasons: d && d.seasons.length ? d.seasons : undefined }, afterPlay);
  }, [player, d, afterPlay]);

  const playMain = useCallback(() => {
    if (!d || !plan) return;
    const meta = metaOf(d);
    if (plan.resume?.hash) {
      const req = progressToRequest(plan.resume);
      open({ ...req, meta: { ...req.meta, ...meta, season: req.meta.season, episode: req.meta.episode, episode_title: req.meta.episode_title } });
      return;
    }
    if (d.type === 'tv') {
      const ep = plan.ep || { season: 1, episode: 1 };
      const saved = entries ? findProgress(entries, ep.season, ep.episode) : null;
      open({ meta: { ...meta, season: ep.season, episode: ep.episode, episode_title: saved?.episode_title || undefined } });
      return;
    }
    open({ meta });
  }, [d, plan, entries, open]);

  const playEpisode = (ep: EpisodeInfo) => {
    if (!d) return;
    const saved = entries ? findProgress(entries, ep.season_number, ep.episode_number) : null;
    const meta = { ...metaOf(d), season: ep.season_number, episode: ep.episode_number };
    if (saved?.hash) {
      const req = progressToRequest(saved);
      open({ ...req, meta: { ...meta, episode_title: saved.episode_title || req.meta.episode_title } });
    } else {
      open({ meta: { ...meta, episode_title: ep.name && !isPlaceholderEpisodeName(ep) ? ep.name : undefined } });
    }
  };

  // Billboard "Play" opens this page with autoplay (once, not again after Back from the player)
  useEffect(() => {
    if (!autoplay || entry.state.autoplayed || !plan || unavailable) return;
    if (availability === null && d) {
      // wait a moment for the availability answer, so an unreleased title shows its date instead
      const timer = setTimeout(() => { entry.state.autoplayed = true; playMain(); }, 800);
      return () => clearTimeout(timer);
    }
    entry.state.autoplayed = true;
    playMain();
  }, [autoplay, plan, availability, unavailable, d, entry, playMain]);

  // ---- Seasons and episodes ----
  const [season, setSeason] = useEntryState<number>('season', 0);
  const activeSeason = d?.seasons.find(s => s.season_number === (season || plan?.ep?.season)) || d?.seasons[0];
  const episodes = useQuery(
    d && activeSeason ? scoped(`season-${d.id}-${activeSeason.season_number}`) : null,
    () => loadSeasonEpisodes(id, activeSeason!),
    6 * 60 * 60 * 1000,
  );
  // A failed load is not cached: numbered entries for now, the next visit asks again
  const episodeList = episodes.data ?? (episodes.failed && activeSeason ? placeholderEpisodes(activeSeason) : undefined);
  const seasonTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(seasonTimer.current), []);

  // The episode Play starts, for its name and synopsis (same cache entry as its season's list)
  const planSeason = d?.seasons.find(s => s.season_number === plan?.ep?.season);
  const planEpisodes = useQuery(
    d && planSeason ? scoped(`season-${d.id}-${planSeason.season_number}`) : null,
    () => loadSeasonEpisodes(id, planSeason!),
    6 * 60 * 60 * 1000,
  );
  const started = type === 'tv' && !!entries && entries.length > 0;
  const planEpisode = started ? planEpisodes.data?.find(e => e.episode_number === plan?.ep?.episode) : undefined;
  const aboutReady = progressReady && (!started || !planSeason || !!planEpisodes.data || planEpisodes.failed);

  // ---- Views ----
  const [view, setView] = useEntryState<View>('view', 'main');
  const firstEpisode = episodeList?.[0];
  const listEpisode = activeSeason && activeSeason.season_number === plan?.ep?.season && episodeList?.some(e => e.episode_number === plan?.ep?.episode)
    ? `ep-${plan.ep.season}-${plan.ep.episode}`
    : firstEpisode ? `ep-${firstEpisode.season_number}-${firstEpisode.episode_number}` : '';

  // Moves the focus into the opened list as soon as it has something to focus
  const enterList = useRef(false);
  const shownView = useRef<View | null>(null);
  useEffect(() => {
    const from = shownView.current;
    shownView.current = view;
    if (from && from !== view) {
      if (view === 'main') {
        focusById(`detail-${from}`);
        return;
      }
      enterList.current = true;
      if (view === 'episodes' && activeSeason) focusById(`season-${activeSeason.season_number}`);
    }
    if (view === 'main') return;
    const enter = () => { if (view === 'episodes' ? focusById(listEpisode) : focusDefault()) enterList.current = false; };
    if (enterList.current) {
      enter();
      return;
    }
    // The focused episode went away with its season. Checked a moment later: on the way back from
    // another page useFocusRestore focuses first
    const timer = setTimeout(() => {
      if (!document.activeElement || document.activeElement === document.body) enter();
    }, 100);
    return () => clearTimeout(timer);
  }, [view, activeSeason, listEpisode, rel.data]);

  useEffect(() => {
    if (view === 'main') return;
    return pushKeyHandler(e => {
      if (document.querySelector('[data-nav-layer]')) return false;
      if (isBack(e)) {
        setView('main');
        return true;
      }
      return atEdge(direction(e));
    });
  }, [view, setView]);

  // Mouse or Magic Remote wheel: the lists move with the focus
  const wheelAt = useRef(0);
  const onWheel = (e: WheelEvent) => {
    const now = Date.now();
    if (!e.deltaY || now - wheelAt.current < 120) return;
    wheelAt.current = now;
    const dir = e.deltaY > 0 ? 'down' : 'up';
    if (!atEdge(dir)) move(dir);
  };

  const [caption, setCaption] = useState('');
  // "Watch the cinema recording anyway": the first press warns, the second plays
  const [cinemaAsk, setCinemaAsk] = useState(false);

  useFocusRestore(!!d || det.failed, d ? 'detail-play' : 'detail-retry');
  // A retry that succeeds lands on Play
  const hadFailed = useRef(false);
  useEffect(() => {
    if (det.failed) hadFailed.current = true;
    else if (d && hadFailed.current) {
      hadFailed.current = false;
      requestAnimationFrame(() => focusById('detail-play'));
    }
  }, [det.failed, d]);

  if (!d) {
    return (
      <div className="screen detail-screen">
        {det.failed ? (
          <div className="empty center">
            <p className="empty-title">{t('detail.notFound')}</p>
            <p>{t('detail.loadFailed')}</p>
            <button type="button" className="btn btn-primary" data-nav data-nav-id="detail-retry" data-nav-default onClick={() => setDetReload(n => n + 1)}>
              {t('common.retry')}
            </button>
            <button type="button" className="btn btn-secondary" data-nav data-nav-id="detail-back" onClick={() => router.back()}>
              {t('player.back')}
            </button>
          </div>
        ) : <Spinner className="center" />}
      </div>
    );
  }

  const facts: string[] = [];
  const year = yearOf(d.date);
  if (year) facts.push(String(year));
  if (d.type === 'movie' && d.runtime > 0) facts.push(i18n.duration(d.runtime));
  if (d.type === 'tv' && d.numberOfSeasons > 0) facts.push(t('detail.seasons', { count: d.numberOfSeasons }));
  const match = matchPercent(d.vote);
  const resume = plan?.resume;
  const resumeLabel = resume && d.type === 'tv' ? episodeLabel(locale, resume.season, resume.episode) : '';
  const nextLabel = !resume && d.type === 'tv' && plan?.ep && entries && entries.length > 0 ? episodeLabel(locale, plan.ep.season, plan.ep.episode) : '';
  // Newest first: the episode watched last, and how many of each season are finished
  const lastWatched = entries?.[0];
  const seasonDone = (s: { season_number: number; episode_count: number }) =>
    (entries || []).filter(p => p.season === s.season_number && isFinished(p)).length >= s.episode_count;

  const actions: { key: string; label: MessageKey; active: boolean; onClick: () => void; icon: ReactElement }[] = [
    {
      key: 'favorite', label: rating.favorite ? 'rating.unfavorite' : 'rating.favorite', active: rating.favorite,
      onClick: () => saveRating({ favorite: !rating.favorite }),
      icon: <Heart className={`btn-icon ${rating.favorite ? 'btn-icon-fill' : ''}`} />,
    },
    { key: 'dislike', label: 'rating.dislike', active: rating.rating === 'dislike', onClick: () => rate('dislike'), icon: <ThumbsDown className="btn-icon" /> },
    { key: 'like', label: 'rating.like', active: rating.rating === 'like', onClick: () => rate('like'), icon: <ThumbsUp className="btn-icon" /> },
    {
      key: 'love', label: 'rating.love', active: rating.rating === 'love', onClick: () => rate('love'),
      icon: <DoubleThumbsUp className="btn-icon" />,
    },
  ];

  const headline = planEpisode && !isPlaceholderEpisodeName(planEpisode) ? planEpisode.name : '';
  const title = logo.data
    ? <img className="detail-logo" src={img(logo.data, 'w500')} alt={d.title} />
    : <h1 className="detail-title">{d.title}</h1>;
  const factLine = (
    <div className="detail-facts">
      {!!match && <span className="match">{t('detail.match', { n: match })}</span>}
      {facts.map((f, i) => <span key={i}>{f}</span>)}
    </div>
  );

  return (
    <div className="screen detail-screen" onWheel={onWheel}>
      <div className="detail-bg">
        {!!d.backdrop && <img className="detail-bg-img" src={img(d.backdrop, 'w1280')} alt="" />}
        <div className={`detail-shade ${view === 'main' ? '' : 'is-list'}`} />
      </div>

      {view === 'main' && (
        <div className="detail-top">
          {title}
          {factLine}
          <div className="detail-about">
            {!!headline && <h2 className="detail-headline">{headline}</h2>}
            {aboutReady && <p className={`detail-overview ${headline || resume ? '' : 'is-long'}`}>{planEpisode?.overview || d.overview || t('detail.noDescription')}</p>}
            {!!resume && (
              <div className="detail-resume">
                <span className="progress-bar"><span style={{ width: `${progressPercent(resume)}%` }} /></span>
                <span>{t('player.timeLeft', { time: i18n.duration(minutesLeft(resume)) })}</span>
              </div>
            )}
          </div>
          <p className="detail-credits">
            {d.cast.length > 0 && <span><b>{t('detail.cast')}:</b> {d.cast.join(', ')}</span>}
            {d.directors.length > 0 && <span><b>{t('detail.director')}:</b> {d.directors.join(', ')}</span>}
            {d.creators.length > 0 && <span><b>{t('detail.createdBy')}:</b> {d.creators.join(', ')}</span>}
            {d.genres.length > 0 && <span><b>{t('detail.genres')}:</b> {d.genres.join(', ')}</span>}
          </p>
          <div className="detail-actions" data-nav-group="detail-actions">
            {actions.map(a => (
              <button
                key={a.key}
                type="button"
                className={`btn-round ${a.active ? 'is-active' : ''}`}
                data-nav
                data-nav-id={`detail-${a.key}`}
                onFocus={() => setCaption(t(a.label))}
                onBlur={() => setCaption('')}
                onClick={a.onClick}
              >
                {a.icon}
              </button>
            ))}
            <span className="action-caption">{caption}</span>
          </div>
          <div className="detail-menu" data-nav-group="detail-menu">
            {/* One element either way, so it keeps the focus when the availability answer arrives */}
            <button
              type="button"
              className="menu-item"
              data-nav
              data-nav-id="detail-play"
              data-nav-default
              onClick={unavailable ? undefined : playMain}
            >
              {unavailable ? (
                <><CalendarClock className="btn-icon" /> {unavailable}</>
              ) : (
                <>
                  <Play className="btn-icon btn-icon-fill" />
                  {t(resume ? 'player.resume' : 'player.play')}
                  {!!(resumeLabel || nextLabel) && <span className="btn-detail">{resumeLabel || nextLabel}</span>}
                </>
              )}
            </button>
            {d.type === 'movie' && availability?.status === 'in_theaters' && (
              <button
                type="button"
                className="menu-item"
                data-nav
                data-nav-id="detail-cinema"
                onBlur={() => setCinemaAsk(false)}
                onClick={() => {
                  if (!cinemaAsk) {
                    setCinemaAsk(true);
                    return;
                  }
                  setCinemaAsk(false);
                  open({ meta: { ...metaOf(d), cinema: true } });
                }}
              >
                <Clapperboard className="btn-icon" /> {t(cinemaAsk ? 'cinema.play' : 'cinema.watchAnyway')}
              </button>
            )}
            {d.seasons.length > 0 && (
              <button type="button" className="menu-item" data-nav data-nav-id="detail-episodes" onClick={() => setView('episodes')}>
                <GalleryVerticalEnd className="btn-icon" /> {t('detail.episodes')}
              </button>
            )}
            {!rel.failed && (!rel.data || rel.data.length > 0) && (
              <button type="button" className="menu-item" data-nav data-nav-id="detail-related" onClick={() => setView('related')}>
                <LayoutGrid className="btn-icon" /> {t('detail.moreLikeThis')}
              </button>
            )}
          </div>
          {cinemaAsk && <p className="detail-note">{t('cinema.confirm')}</p>}
        </div>
      )}

      {view === 'episodes' && activeSeason && (
        <>
          <div className="detail-side">
            {title}
            {factLine}
            <div className="season-list" data-scroll-y="edge" data-scroll-pad="3">
              <div className="season-items" data-scroll-content data-nav-group="seasons">
                {d.seasons.map(s => {
                  const active = activeSeason.season_number === s.season_number;
                  return (
                    <button
                      key={s.season_number}
                      type="button"
                      className={`menu-item season-item ${active ? 'is-active' : ''}`}
                      data-nav
                      data-nav-id={`season-${s.season_number}`}
                      data-nav-default={active ? '' : undefined}
                      onFocus={() => {
                        clearTimeout(seasonTimer.current);
                        if (active) return;
                        enterList.current = false;
                        seasonTimer.current = setTimeout(() => setSeason(s.season_number), 300);
                      }}
                      onClick={() => {
                        clearTimeout(seasonTimer.current);
                        if (active && focusById(listEpisode)) return;
                        enterList.current = true;
                        setSeason(s.season_number);
                      }}
                    >
                      {t('detail.season', { n: s.season_number })}
                      <span className="season-count">{t('detail.episodeCount', { count: s.episode_count })}</span>
                      {seasonDone(s) && <Check className="season-check" aria-label={t('detail.watched')} />}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
          <div className="detail-pane">
            <h2 className="pane-title">{t('detail.season', { n: activeSeason.season_number })}</h2>
            {/* The padding keeps the episode before the focused one in view */}
            <div className="episode-list" data-scroll-y="edge" data-scroll-pad="10">
              <div key={activeSeason.season_number} className="episode-items" data-scroll-content data-nav-group={`episodes-${activeSeason.season_number}`}>
                {!episodeList && [0, 1, 2, 3].map(i => <div key={i} className="episode-row"><span className="episode-still" /></div>)}
                {episodeList && episodeList.map(ep => {
                  const p = entries ? findProgress(entries, ep.season_number, ep.episode_number) : null;
                  const future = isFuture(ep.air_date);
                  const navId = `ep-${ep.season_number}-${ep.episode_number}`;
                  const watched = !!p && isFinished(p);
                  const isLast = !!p && p === lastWatched;
                  return (
                    <button
                      key={ep.episode_number}
                      type="button"
                      className={`episode-row ${watched ? 'is-watched' : ''}`}
                      data-nav
                      data-nav-id={navId}
                      data-nav-default={navId === listEpisode ? '' : undefined}
                      onClick={() => playEpisode(ep)}
                    >
                      <span className="episode-still">
                        <CardImage src={img(ep.still_path || d.backdrop, 'w500')} />
                        <span className="episode-tag">{episodeLabel(locale, ep.season_number, ep.episode_number)}</span>
                        {isLast && <span className="episode-last">{t('detail.lastWatched')}</span>}
                        {watched && <span className="episode-check"><Check aria-label={t('detail.watched')} /></span>}
                        {!!p && p.position > 0 && <span className="card-progress"><span style={{ width: `${progressPercent(p)}%` }} /></span>}
                      </span>
                      <span className="episode-text">
                        <span className="episode-name">{isPlaceholderEpisodeName(ep) ? t('detail.episodeN', { n: ep.episode_number }) : ep.name}</span>
                        {!!ep.overview && <span className="episode-overview">{ep.overview}</span>}
                        <span className="episode-meta">
                          {future
                            ? t('availability.airsOn', { date: i18n.date(ep.air_date) })
                            : p && !watched && p.position > 0 && p.duration > 0
                              ? t('player.timeLeft', { time: i18n.duration(minutesLeft(p)) })
                              : ep.runtime > 0 ? i18n.duration(ep.runtime) : ''}
                        </span>
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
        </>
      )}

      {view === 'related' && (
        <div className="detail-related">
          <h2 className="pane-title">{t('detail.moreLikeThis')}</h2>
          <div className="related-list" data-scroll-y="edge" data-scroll-pad="3">
            <div className="related-items" data-scroll-content data-nav-group="related">
              {!rel.data && <Spinner />}
              {rel.data && rel.data.map(item => (
                <button
                  key={item.key}
                  type="button"
                  className="card card-backdrop related-card"
                  data-nav
                  data-nav-id={`related:${item.key}`}
                  onClick={() => router.push({ name: 'detail', id: item.id, type: item.type })}
                >
                  <CardImage src={img(item.backdrop || item.poster, 'w500')} />
                  <span className="card-caption">{item.title}</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
