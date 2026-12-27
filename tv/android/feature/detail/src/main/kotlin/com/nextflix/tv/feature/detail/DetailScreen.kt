package com.nextflix.tv.feature.detail

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusRestorer
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import androidx.tv.material3.Icon
import androidx.tv.material3.LocalContentColor
import androidx.tv.material3.Text
import com.nextflix.tv.core.core
import com.nextflix.tv.core.i18n.Formats
import com.nextflix.tv.core.i18n.LocalAppLanguage
import com.nextflix.tv.core.i18n.strings
import com.nextflix.tv.core.model.AvailabilityStatus
import com.nextflix.tv.core.model.Details
import com.nextflix.tv.core.model.MediaType
import com.nextflix.tv.core.model.RatingValue
import com.nextflix.tv.core.nav.LocalNavEntry
import com.nextflix.tv.core.nav.Navigator
import com.nextflix.tv.core.nav.PlayRequest
import com.nextflix.tv.core.nav.Route
import com.nextflix.tv.core.net.TmdbImages
import com.nextflix.tv.core.ui.components.ButtonStyle
import com.nextflix.tv.core.ui.components.LoadingBox
import com.nextflix.tv.core.ui.components.NfButton
import com.nextflix.tv.core.ui.components.ProgressBar
import com.nextflix.tv.core.ui.components.RoundIconButton
import com.nextflix.tv.core.ui.focus.FocusRestore
import com.nextflix.tv.core.ui.focus.awaitFocus
import com.nextflix.tv.core.ui.focus.restorableFocus
import com.nextflix.tv.core.ui.focus.tryFocus
import com.nextflix.tv.core.ui.icons.DoubleThumbsUp
import com.nextflix.tv.core.ui.icons.Lucide
import com.nextflix.tv.core.ui.icons.filled
import com.nextflix.tv.core.ui.theme.Dimens
import com.nextflix.tv.core.ui.theme.NfColors
import com.nextflix.tv.core.ui.theme.NfType
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val KEY_PLAY = "detail-play"
private const val KEY_RETRY = "detail-retry"
private const val KEY_EPISODES = "detail-episodes"
private const val KEY_RELATED = "detail-related"

private val PageWidth = 448.dp
private val PlayIcon by lazy { Lucide.Play.filled() }
private val HeartIcon by lazy { Lucide.Heart.filled() }

/** The page itself, and the two lists its menu opens over the same background. */
private enum class DetailView { Main, Episodes, Related }

/**
 * Detail page (webOS screens/DetailScreen.tsx). Public entry point of :feature:detail; the signature is fixed.
 *
 * Title info over the backdrop, thumbs and Favorites, and a menu: Play / Resume (the play plan, see [planOf]),
 * Episodes and More Like This, which open as lists over the same background. What Play starts is warmed up while the
 * page shows and released after a grace when it is left. [Route.Detail.autoplay] starts playback once the plan is
 * known.
 */
@Composable
fun DetailScreen(route: Route.Detail, nav: Navigator) {
    val core = core()
    val vm: DetailViewModel = viewModel { DetailViewModel(core, route.type, route.tmdbId) }
    val load by vm.load.collectAsStateWithLifecycle()
    val entry = LocalNavEntry.current

    DisposableEffect(vm) { onDispose { vm.leave() } }
    LaunchedEffect(vm) { vm.refreshProgressIfStale() }

    Box(Modifier.fillMaxSize().background(NfColors.Background)) {
        when (val l = load) {
            DetailLoad.Loading -> LoadingBox()
            DetailLoad.Failed -> DetailError(onRetry = vm::retry, onBack = { nav.back() })
            is DetailLoad.Ready -> DetailContent(l.details, vm, nav, route.autoplay)
        }
    }

    FocusRestore(ready = load != DetailLoad.Loading, fallbackKey = if (load is DetailLoad.Ready) KEY_PLAY else KEY_RETRY)

    // A retry that succeeds lands on Play
    var hadFailed by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(load) {
        if (load == DetailLoad.Failed) {
            hadFailed = true
        } else if (load is DetailLoad.Ready && hadFailed) {
            hadFailed = false
            entry?.awaitFocus(KEY_PLAY)
        }
    }
}

@Composable
private fun DetailError(onRetry: () -> Unit, onBack: () -> Unit) {
    val s = detailStrings.current()
    val cs = strings()
    Column(
        Modifier.fillMaxSize(),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        Text(s.notFound, style = NfType.Body.copy(fontSize = 17.6.sp, lineHeight = 24.sp), color = Color.White)
        Spacer(Modifier.height(8.dp))
        Text(s.loadFailed, style = NfType.Body.copy(fontSize = 13.6.sp), color = NfColors.Muted)
        Spacer(Modifier.height(16.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            NfButton(cs.retry, onRetry, Modifier.restorableFocus(KEY_RETRY))
            NfButton(cs.back, onBack, Modifier.restorableFocus("detail-back"), style = ButtonStyle.Secondary)
        }
    }
}

@Composable
private fun DetailContent(d: Details, vm: DetailViewModel, nav: Navigator, autoplay: Boolean) {
    val core = core()
    val language = LocalAppLanguage.current
    val cs = strings()
    val navEntry = LocalNavEntry.current
    val scope = rememberCoroutineScope()

    val entries by vm.progress.collectAsStateWithLifecycle()
    val plan by vm.plan.collectAsStateWithLifecycle()
    val availability by vm.availability.collectAsStateWithLifecycle()
    val related by vm.related.collectAsStateWithLifecycle()
    val episodes by vm.episodes.collectAsStateWithLifecycle()
    val pickedSeason by vm.season.collectAsStateWithLifecycle()
    val logo by vm.logo.collectAsStateWithLifecycle()

    val unavailable = unavailableText(availability, cs, language)
    val planSeason = d.seasons.firstOrNull { it.seasonNumber == plan?.ep?.season }
    val activeSeason = d.seasons.firstOrNull { it.seasonNumber == pickedSeason } ?: planSeason ?: d.seasons.firstOrNull()

    val open: (PlayRequest) -> Unit = { request ->
        vm.onOpenPlayer()
        nav.push(Route.Player(request))
    }
    val playMain = rememberUpdatedState {
        val p = plan
        if (p != null) open(d.mainRequest(p, entries.orEmpty(), p.ep?.let { episodes[it.season]?.items }))
    }

    LaunchedEffect(plan) { plan?.let { vm.warm(d, it) } }

    // Billboard / Surprise "Play" opens the page with autoplay: once, not again after Back from the player
    LaunchedEffect(autoplay, plan, availability, unavailable) {
        if (!autoplay || vm.autoplayed || plan == null || unavailable != null) return@LaunchedEffect
        // Wait a moment for the availability answer, so an unreleased title shows its date instead
        if (availability == null) delay(800)
        vm.autoplayed = true
        playMain.value()
    }

    LaunchedEffect(activeSeason, planSeason) { listOfNotNull(activeSeason, planSeason).forEach(vm::ensureEpisodes) }

    var view by rememberSaveable { mutableStateOf(DetailView.Main) }
    // The opened list takes the focus as soon as it has something to focus
    var enterList by remember { mutableStateOf(false) }
    val openList: (DetailView) -> Unit = {
        view = it
        enterList = true
    }
    val closeList: (String) -> Unit = { item ->
        view = DetailView.Main
        enterList = false
        scope.launch { navEntry?.awaitFocus(item) }
    }
    BackHandler(enabled = view != DetailView.Main) { closeList(if (view == DetailView.Episodes) KEY_EPISODES else KEY_RELATED) }

    // Nothing to show there: the focus leaves the menu item (or its view) before it goes away
    var hasRelated by remember { mutableStateOf(related?.isEmpty() != true) }
    LaunchedEffect(related) {
        if (related?.isEmpty() != true) return@LaunchedEffect
        if (view == DetailView.Related) closeList(KEY_PLAY) else if (navEntry?.focusedKey == KEY_RELATED) navEntry.tryFocus(KEY_PLAY)
        hasRelated = false
    }

    val logoRatio = rememberSaveable(logo) { mutableFloatStateOf(0f) }

    DetailBackground(core.imageUrl(d.backdrop, TmdbImages.W1280), dimmed = view != DetailView.Main)
    when (view) {
        DetailView.Main -> MainView(
            d = d,
            vm = vm,
            about = aboutOf(d, plan, entries, planSeason?.let { episodes[it.seasonNumber]?.items }),
            unavailable = unavailable,
            inTheaters = d.type == MediaType.Movie && availability?.status == AvailabilityStatus.InTheaters,
            hasRelated = hasRelated,
            header = {
                TitleOrLogo(d, logo, logoRatio, maxWidth = 320.dp, maxHeight = 88.dp, titleSize = 36.8.sp)
                FactLine(d)
            },
            onPlay = { playMain.value() },
            onCinema = { open(d.cinemaRequest()) },
            onEpisodes = { openList(DetailView.Episodes) },
            onRelated = { openList(DetailView.Related) },
        )
        DetailView.Episodes -> if (activeSeason != null) {
            EpisodesView(
                d = d,
                header = {
                    TitleOrLogo(d, logo, logoRatio, maxWidth = 240.dp, maxHeight = 72.dp, titleSize = 27.2.sp)
                    FactLine(d)
                },
                season = activeSeason,
                episodes = episodes[activeSeason.seasonNumber]?.items,
                entries = entries.orEmpty(),
                plan = plan,
                enter = enterList,
                onEnter = { enterList = it },
                onSeason = vm::selectSeason,
                onEpisode = { open(d.episodeRequest(it, entries.orEmpty())) },
            )
        }
        DetailView.Related -> RelatedView(
            related = related,
            enter = enterList,
            onEntered = { enterList = false },
            onTitle = { nav.push(Route.Detail(it.type, it.id)) },
        )
    }
}

@Composable
private fun MainView(
    d: Details,
    vm: DetailViewModel,
    about: About?,
    unavailable: String?,
    inTheaters: Boolean,
    hasRelated: Boolean,
    header: @Composable () -> Unit,
    onPlay: () -> Unit,
    onCinema: () -> Unit,
    onEpisodes: () -> Unit,
    onRelated: () -> Unit,
) {
    val language = LocalAppLanguage.current
    val s = detailStrings.current()
    val cs = strings()
    val entries by vm.progress.collectAsStateWithLifecycle()
    val plan by vm.plan.collectAsStateWithLifecycle()
    val resume = plan?.resume
    // "Watch the cinema recording anyway": the first press warns, the second plays
    var cinemaAsk by remember { mutableStateOf(false) }

    Column(Modifier.padding(start = Dimens.ScreenPadH, top = PageTop).width(PageWidth)) {
        header()
        Column(Modifier.heightIn(min = 91.2.dp)) {
            if (about != null) AboutText(about, short = resume != null, s.noDescription)
            if (resume != null) {
                Row(Modifier.padding(top = 11.2.dp), verticalAlignment = Alignment.CenterVertically) {
                    ProgressBar(resume.fraction, Modifier.width(192.dp), height = 3.2.dp)
                    Spacer(Modifier.width(11.2.dp))
                    Text(cs.timeLeft(Formats.duration(language, minutesLeft(resume))), style = NfType.BodySmall, color = NfColors.Muted)
                }
            }
        }
        Spacer(Modifier.height(11.2.dp))
        Credit(s.cast, d.cast)
        Credit(s.director, d.directors)
        Credit(s.createdBy, d.creators)
        Credit(s.genres, d.genres)

        RatingRow(vm, Modifier.padding(top = 14.4.dp))

        // Wider only when a label needs it
        Column(Modifier.padding(top = 11.2.dp).offset(x = -MenuInset).widthIn(min = 272.dp).width(IntrinsicSize.Max)) {
            // One item either way, so the focus stays when the availability answer arrives
            MenuItem({ if (unavailable == null) onPlay() }, Modifier.restorableFocus(KEY_PLAY)) {
                if (unavailable != null) {
                    MenuLabel(unavailable, Lucide.CalendarClock)
                } else {
                    val ep = plan?.ep?.takeIf { !entries.isNullOrEmpty() }
                    MenuLabel(if (resume != null) cs.resume else cs.play, PlayIcon, detail = Formats.episode(language, ep?.season, ep?.episode))
                }
            }
            if (inTheaters) {
                MenuItem(
                    onClick = {
                        if (cinemaAsk) onCinema()
                        cinemaAsk = !cinemaAsk
                    },
                    modifier = Modifier
                        .restorableFocus("detail-cinema")
                        .onFocusChanged { if (!it.isFocused) cinemaAsk = false },
                ) {
                    MenuLabel(if (cinemaAsk) s.cinemaPlay else s.cinemaWatchAnyway, Lucide.Clapperboard)
                }
            }
            if (d.seasons.isNotEmpty()) {
                MenuItem(onEpisodes, Modifier.restorableFocus(KEY_EPISODES)) { MenuLabel(s.episodes, Lucide.GalleryVerticalEnd) }
            }
            if (hasRelated) {
                MenuItem(onRelated, Modifier.restorableFocus(KEY_RELATED)) { MenuLabel(s.moreLikeThis, Lucide.LayoutGrid) }
            }
        }
        if (cinemaAsk) {
            Text(s.cinemaConfirm, style = NfType.BodySmall, color = NfColors.Muted, modifier = Modifier.padding(top = 6.4.dp))
        }
    }
}

@Composable
private fun AboutText(about: About, short: Boolean, fallback: String) {
    val headline = about.headline.isNotEmpty()
    if (headline) {
        Text(
            about.headline,
            style = textStyle(16.sp, 20.sp, FontWeight.ExtraBold),
            color = Color.White,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.padding(top = 12.8.dp),
        )
    }
    Text(
        about.overview.ifEmpty { fallback },
        style = textStyle(13.6.sp, 20.4.sp),
        color = NfColors.TextSoft,
        maxLines = if (headline || short) 3 else 4,
        overflow = TextOverflow.Ellipsis,
        modifier = Modifier.padding(top = if (headline) 4.8.dp else 9.6.dp),
    )
}

@Composable
private fun Credit(label: String, names: List<String>) {
    if (names.isEmpty()) return
    Text(
        buildAnnotatedString {
            withStyle(SpanStyle(color = Color.White, fontWeight = FontWeight.SemiBold)) { append("$label: ") }
            append(names.joinToString(", "))
        },
        style = textStyle(11.2.sp, 17.9.sp),
        color = NfColors.Muted,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
    )
}

private class RatingAction(
    val key: String,
    val label: String,
    val active: Boolean,
    val onClick: () -> Unit,
    val icon: @Composable () -> Unit,
)

/** Favorite and the thumbs; the focused one's label shows beside them. */
@Composable
private fun RatingRow(vm: DetailViewModel, modifier: Modifier = Modifier) {
    val s = detailStrings.current()
    val rating by vm.rating.collectAsStateWithLifecycle()
    var focused by remember { mutableStateOf("") }

    @Composable
    fun icon(image: ImageVector) = Icon(image, contentDescription = null, modifier = Modifier.size(17.dp))
    val actions = listOf(
        RatingAction("favorite", if (rating.favorite) s.unfavorite else s.favorite, rating.favorite, vm::toggleFavorite) {
            icon(if (rating.favorite) HeartIcon else Lucide.Heart)
        },
        RatingAction("dislike", s.dislike, rating.rating == RatingValue.Dislike, { vm.rate(RatingValue.Dislike) }) { icon(Lucide.ThumbsDown) },
        RatingAction("like", s.like, rating.rating == RatingValue.Like, { vm.rate(RatingValue.Like) }) { icon(Lucide.ThumbsUp) },
        RatingAction("love", s.love, rating.rating == RatingValue.Love, { vm.rate(RatingValue.Love) }) {
            DoubleThumbsUp(LocalContentColor.current, Modifier.size(17.dp))
        },
    )
    Row(modifier.focusRestorer(), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
        actions.forEach { action ->
            RoundIconButton(
                onClick = action.onClick,
                contentDescription = action.label,
                active = action.active,
                modifier = Modifier
                    .restorableFocus("detail-${action.key}")
                    .onFocusChanged { if (it.isFocused) focused = action.key else if (focused == action.key) focused = "" },
                content = action.icon,
            )
        }
        Text(
            actions.firstOrNull { it.key == focused }?.label.orEmpty(),
            style = NfType.BodySmall,
            color = NfColors.Muted,
            maxLines = 1,
            modifier = Modifier.padding(start = 4.8.dp),
        )
    }
}
