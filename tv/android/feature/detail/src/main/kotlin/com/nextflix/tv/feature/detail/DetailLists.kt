package com.nextflix.tv.feature.detail

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.gestures.LocalBringIntoViewSpec
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.focus.FocusDirection
import androidx.compose.ui.focus.FocusEnterExitScope
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.Icon
import androidx.tv.material3.Text
import com.nextflix.tv.core.model.Details
import com.nextflix.tv.core.model.EpisodeInfo
import com.nextflix.tv.core.model.SeasonInfo
import com.nextflix.tv.core.model.StreamProgress
import com.nextflix.tv.core.model.Title
import com.nextflix.tv.core.nav.LocalNavEntry
import com.nextflix.tv.core.ui.components.BackdropCard
import com.nextflix.tv.core.ui.components.Spinner
import com.nextflix.tv.core.ui.focus.awaitFocus
import com.nextflix.tv.core.ui.focus.restorableFocus
import com.nextflix.tv.core.ui.focus.tryFocus
import com.nextflix.tv.core.ui.icons.Lucide
import com.nextflix.tv.core.ui.theme.Dimens
import com.nextflix.tv.core.ui.theme.NfType
import kotlinx.coroutines.delay

// Kept free around the focused element; for episodes enough to keep the one before it in view
private val EpisodePad = 80.dp
private val ListPad = 24.dp
private val EpisodeGap = 16.dp
private val EpisodesTop = 8.dp

private fun seasonKey(season: Int) = "season-$season"
private fun EpisodeInfo.focusKey() = "ep-$seasonNumber-$episodeNumber"

/** Up / Down at the end of a list stays in it; [onSideEnter] runs when the focus comes in from the list beside it. */
private fun Modifier.listFocus(onSideEnter: FocusEnterExitScope.() -> Unit): Modifier = focusProperties {
    onEnter = {
        if (requestedFocusDirection == FocusDirection.Left || requestedFocusDirection == FocusDirection.Right) onSideEnter()
    }
    onExit = {
        if (requestedFocusDirection == FocusDirection.Up || requestedFocusDirection == FocusDirection.Down) cancelFocusChange()
    }
}.focusGroup()

/**
 * Seasons on the left, the chosen one's episodes on the right. [enter]: the episodes take the focus as soon as they
 * are there (the view was opened, or OK on a season); [onEnter] turns that on and off.
 */
@Composable
internal fun EpisodesView(
    d: Details,
    header: @Composable () -> Unit,
    season: SeasonInfo,
    episodes: List<EpisodeInfo>?,
    entries: List<StreamProgress>,
    plan: PlayPlan?,
    enter: Boolean,
    onEnter: (Boolean) -> Unit,
    onSeason: (Int) -> Unit,
    onEpisode: (EpisodeInfo) -> Unit,
) {
    val nav = LocalNavEntry.current
    val number = season.seasonNumber

    // The season whose episodes show once the focus rested on it, so passing by does not load them
    var next by remember { mutableStateOf<Int?>(null) }
    LaunchedEffect(next) {
        next?.let {
            delay(300)
            next = null
            onSeason(it)
        }
    }

    // The focused episode goes away with its season (Android then focuses any season): go on in the new list
    val leaving = remember(number) { nav?.focusedKey.orEmpty().let { it.startsWith("ep-") && !it.startsWith("ep-$number-") } }
    LaunchedEffect(number) {
        if (leaving) {
            next = null
            onEnter(true)
        }
    }

    val openSeason: (Int) -> Unit = {
        next = null
        onSeason(it)
        onEnter(true)
    }

    Box(Modifier.fillMaxSize()) {
        Column(Modifier.padding(start = Dimens.ScreenPadH - MenuInset, top = PageTop).width(283.2.dp).fillMaxHeight()) {
            Column(Modifier.padding(start = MenuInset)) { header() }
            SeasonList(
                seasons = d.seasons,
                active = number,
                entries = entries,
                onFocused = { focused ->
                    next = focused.takeIf { it != number }
                    if (next != null) onEnter(false)
                },
                onClick = openSeason,
                modifier = Modifier.padding(top = 20.8.dp),
            )
        }
        Column(Modifier.padding(start = 392.dp, end = 40.dp).fillMaxSize()) {
            ListTitle(detailStrings.current().season(number), Modifier.padding(start = 8.dp))
            key(number) {
                EpisodeList(
                    d = d,
                    season = number,
                    episodes = episodes,
                    entries = entries,
                    plan = plan,
                    enter = enter,
                    onEntered = { onEnter(false) },
                    onSideEnter = { target ->
                        val waiting = next
                        if (waiting != null) {
                            cancelFocusChange()
                            openSeason(waiting)
                        } else if (target != null) {
                            nav?.tryFocus(target)
                        }
                    },
                    onEpisode = onEpisode,
                )
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun SeasonList(
    seasons: List<SeasonInfo>,
    active: Int,
    entries: List<StreamProgress>,
    onFocused: (Int) -> Unit,
    onClick: (Int) -> Unit,
    modifier: Modifier = Modifier,
) {
    val s = detailStrings.current()
    val nav = LocalNavEntry.current
    BoxWithConstraints(modifier.fillMaxSize()) {
        val (first, offset) = with(LocalDensity.current) {
            val row = MenuItemHeight.roundToPx()
            val index = seasons.indexOfFirst { it.seasonNumber == active }.coerceAtLeast(0)
            listStart(index, item = row, step = row, top = 0, pad = ListPad.roundToPx(), viewport = maxHeight.roundToPx())
        }
        val state = rememberLazyListState(first, offset)
        // The season can change without the focus here (the plan moved on): keep it in reach of Left
        LaunchedEffect(active) {
            if (state.layoutInfo.visibleItemsInfo.none { it.key == active }) state.scrollToItem(first, offset)
        }
        CompositionLocalProvider(LocalBringIntoViewSpec provides rememberEdgeBringIntoView(ListPad)) {
            LazyColumn(
                state = state,
                modifier = Modifier.fillMaxSize().listFocus { nav?.tryFocus(seasonKey(active)) },
                contentPadding = PaddingValues(bottom = 32.dp),
            ) {
                items(seasons, key = { it.seasonNumber }) { season ->
                    val number = season.seasonNumber
                    var focused by remember { mutableStateOf(false) }
                    MenuItem(
                        onClick = { onClick(number) },
                        selected = number == active,
                        modifier = Modifier
                            .restorableFocus(seasonKey(number))
                            .onFocusChanged {
                                focused = it.isFocused
                                if (it.isFocused) onFocused(number)
                            },
                    ) {
                        MenuLabel(s.season(number))
                        Spacer(Modifier.weight(1f))
                        if (focused || number == active) {
                            Text(
                                s.episodeCount(season.episodeCount),
                                style = NfType.Button.copy(fontSize = 11.2.sp),
                                maxLines = 1,
                                modifier = Modifier.alpha(0.75f),
                            )
                        }
                        if (seasonFinished(season, entries)) {
                            Spacer(Modifier.width(8.dp))
                            Icon(Lucide.Check, contentDescription = s.watched, modifier = Modifier.size(16.dp))
                        }
                    }
                }
            }
        }
    }
}

/** [onSideEnter] gets the episode to focus: the last focused one, else the one the list opens on. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun EpisodeList(
    d: Details,
    season: Int,
    episodes: List<EpisodeInfo>?,
    entries: List<StreamProgress>,
    plan: PlayPlan?,
    enter: Boolean,
    onEntered: () -> Unit,
    onSideEnter: FocusEnterExitScope.(target: String?) -> Unit,
    onEpisode: (EpisodeInfo) -> Unit,
) {
    val nav = LocalNavEntry.current
    if (episodes == null) {
        Column(Modifier.padding(start = 8.dp, top = EpisodesTop), verticalArrangement = Arrangement.spacedBy(EpisodeGap)) {
            repeat(3) { EpisodeSkeleton() }
        }
        LaunchedEffect(enter) { if (enter) nav?.awaitFocus(seasonKey(season)) }
        return
    }

    val start = startIndex(plan, episodes)
    val startKey = episodes.getOrNull(start)?.focusKey()
    var lastFocused by remember { mutableStateOf<String?>(null) }
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val (first, offset) = with(LocalDensity.current) {
            val row = EpisodeRowHeight.roundToPx()
            listStart(start, row, row + EpisodeGap.roundToPx(), EpisodesTop.roundToPx(), EpisodePad.roundToPx(), maxHeight.roundToPx())
        }
        val state = rememberLazyListState(first, offset)

        LaunchedEffect(enter, startKey) {
            if (!enter) return@LaunchedEffect
            if (startKey == null) {
                nav?.awaitFocus(seasonKey(season))
                return@LaunchedEffect
            }
            if (state.layoutInfo.visibleItemsInfo.none { it.index == start }) state.scrollToItem(first, offset)
            if (nav?.awaitFocus(startKey) == true) onEntered()
        }

        CompositionLocalProvider(LocalBringIntoViewSpec provides rememberEdgeBringIntoView(EpisodePad)) {
            LazyColumn(
                state = state,
                modifier = Modifier.fillMaxSize().listFocus { onSideEnter(lastFocused ?: startKey) },
                contentPadding = PaddingValues(start = 8.dp, top = EpisodesTop, bottom = 48.dp),
                verticalArrangement = Arrangement.spacedBy(EpisodeGap),
            ) {
                items(episodes, key = { it.episodeNumber }) { episode ->
                    val key = episode.focusKey()
                    EpisodeRow(
                        episode = episode,
                        fallbackImage = d.backdrop,
                        marks = remember(episode, entries) { watchMarks(episode, entries) },
                        onClick = { onEpisode(episode) },
                        modifier = Modifier
                            .restorableFocus(key)
                            .onFocusChanged { if (it.isFocused) lastFocused = key },
                    )
                }
            }
        }
    }
}

/** More Like This: a grid of four columns; [related] null while loading. [enter]: see [EpisodesView]. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun RelatedView(related: List<Title>?, enter: Boolean, onEntered: () -> Unit, onTitle: (Title) -> Unit) {
    val nav = LocalNavEntry.current
    LaunchedEffect(enter, related) {
        val first = related?.firstOrNull() ?: return@LaunchedEffect
        if (enter && nav?.awaitFocus("related:${first.key}") == true) onEntered()
    }
    Column(Modifier.padding(horizontal = Dimens.ScreenPadH).fillMaxSize()) {
        ListTitle(detailStrings.current().moreLikeThis)
        if (related == null) {
            Spinner(Modifier.padding(top = 12.8.dp))
            return@Column
        }
        CompositionLocalProvider(LocalBringIntoViewSpec provides rememberEdgeBringIntoView(ListPad)) {
            LazyVerticalGrid(
                columns = GridCells.Fixed(4),
                contentPadding = PaddingValues(top = 12.8.dp, bottom = 32.dp),
                horizontalArrangement = Arrangement.spacedBy(12.8.dp),
                verticalArrangement = Arrangement.spacedBy(14.4.dp),
            ) {
                items(related, key = { it.key }) { title ->
                    BackdropCard(
                        title,
                        onClick = { onTitle(title) },
                        modifier = Modifier.restorableFocus("related:${title.key}"),
                        width = 198.4.dp,
                        height = 112.dp,
                        instant = false,
                    )
                }
            }
        }
    }
}
