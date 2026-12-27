package com.nextflix.tv.feature.detail

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.BringIntoViewSpec
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.MutableFloatState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.min
import androidx.compose.ui.unit.sp
import androidx.tv.material3.ClickableSurfaceDefaults
import androidx.tv.material3.Icon
import androidx.tv.material3.Surface
import androidx.tv.material3.Text
import coil3.compose.AsyncImage
import com.nextflix.tv.core.core
import com.nextflix.tv.core.i18n.Formats
import com.nextflix.tv.core.i18n.LocalAppLanguage
import com.nextflix.tv.core.i18n.strings
import com.nextflix.tv.core.model.Details
import com.nextflix.tv.core.model.EpisodeInfo
import com.nextflix.tv.core.model.MediaType
import com.nextflix.tv.core.model.matchPercent
import com.nextflix.tv.core.net.TmdbImages
import com.nextflix.tv.core.ui.components.CardImage
import com.nextflix.tv.core.ui.components.ProgressBar
import com.nextflix.tv.core.ui.icons.Lucide
import com.nextflix.tv.core.ui.theme.Dimens
import com.nextflix.tv.core.ui.theme.NfColors
import com.nextflix.tv.core.ui.theme.NfType
import kotlin.math.min

internal val PageTop = 36.dp
internal val MenuItemHeight = 35.2.dp
/** A menu item's box reaches this far out to the left, so its icon lines up with the text above. */
internal val MenuInset = 11.2.dp
internal val EpisodeRowHeight = 130.4.dp

private val EpisodeStillWidth = 232.dp
private val MatchGreen = Color(0xFF46D369)
private val MenuText = Color(0xFFD2D2D2)
private val StillShape = RoundedCornerShape(4.dp)

/** Body text whose first and last line are as tall as the others, as in CSS (Compose trims them). */
internal fun textStyle(size: TextUnit, line: TextUnit, weight: FontWeight = FontWeight.Normal): TextStyle = NfType.Body.copy(
    fontSize = size,
    fontWeight = weight,
    lineHeight = line,
    lineHeightStyle = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.None),
)

/** Scrolls only when the focused element is closer than [padding] to an edge (webOS "edge" lists). */
@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun rememberEdgeBringIntoView(padding: Dp): BringIntoViewSpec {
    val pad = with(LocalDensity.current) { padding.toPx() }
    return remember(pad) {
        object : BringIntoViewSpec {
            override fun calculateScrollDistance(offset: Float, size: Float, containerSize: Float): Float = when {
                offset < pad -> offset - pad
                offset + size > containerSize - pad -> min(offset + size - containerSize + pad, offset - pad)
                else -> 0f
            }
        }
    }
}

/** Full-screen backdrop, darkened on the left; [dimmed] evenly under a list. */
@Composable
internal fun DetailBackground(url: String, dimmed: Boolean) {
    Box(Modifier.fillMaxSize()) {
        CardImage(url, Modifier.fillMaxSize())
        val shade = if (dimmed) {
            Modifier.background(Color.Black.copy(alpha = 0.86f))
        } else {
            Modifier.background(
                Brush.horizontalGradient(
                    0f to Color.Black.copy(alpha = 0.94f),
                    0.36f to Color.Black.copy(alpha = 0.84f),
                    0.56f to Color.Black.copy(alpha = 0.45f),
                    0.78f to Color.Transparent,
                ),
            )
        }
        Box(Modifier.fillMaxSize().then(shade))
    }
}

private const val LOGO_FAILED = -1f

/**
 * The title's logo, as large as fits [maxWidth] x [maxHeight], or its name when there is none. [ratio]: the logo's
 * width / height, kept by the page (0 until the image was loaded).
 */
@Composable
internal fun TitleOrLogo(d: Details, logo: String, ratio: MutableFloatState, maxWidth: Dp, maxHeight: Dp, titleSize: TextUnit) {
    if (logo.isEmpty() || ratio.floatValue == LOGO_FAILED) {
        Text(
            d.title,
            style = textStyle(titleSize, titleSize * 1.05f, FontWeight.ExtraBold),
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.padding(bottom = 11.2.dp),
        )
        return
    }
    val known = ratio.floatValue > 0
    val width = if (known) min(maxWidth, maxHeight * ratio.floatValue) else maxWidth
    AsyncImage(
        model = core().imageUrl(logo, TmdbImages.W780),
        contentDescription = d.title,
        contentScale = ContentScale.Fit,
        alignment = Alignment.TopStart,
        onSuccess = {
            val image = it.result.image
            ratio.floatValue = image.width.toFloat() / image.height.coerceAtLeast(1)
        },
        onError = { ratio.floatValue = LOGO_FAILED },
        modifier = Modifier.padding(bottom = 14.4.dp).size(width, if (known) width / ratio.floatValue else maxHeight),
    )
}

/** Match %, year, seasons or runtime. */
@Composable
internal fun FactLine(d: Details) {
    val language = LocalAppLanguage.current
    val s = strings()
    val style = NfType.Fact.copy(fontSize = 13.6.sp)
    val match = matchPercent(d.vote)
    Row(horizontalArrangement = Arrangement.spacedBy(12.8.dp)) {
        if (match > 0) Text(s.match(match), style = style, color = MatchGreen)
        d.year?.let { Text(it.toString(), style = style, color = NfColors.Muted) }
        if (d.type == MediaType.Movie && d.runtime > 0) Text(Formats.duration(language, d.runtime), style = style, color = NfColors.Muted)
        if (d.type == MediaType.Tv && d.numberOfSeasons > 0) Text(s.seasons(d.numberOfSeasons), style = style, color = NfColors.Muted)
    }
}

/** One line of the page's menu and of the season list: white when focused, grey when [selected]. */
@Composable
internal fun MenuItem(onClick: () -> Unit, modifier: Modifier = Modifier, selected: Boolean = false, content: @Composable RowScope.() -> Unit) {
    Surface(
        onClick = onClick,
        modifier = modifier.fillMaxWidth().height(MenuItemHeight),
        shape = ClickableSurfaceDefaults.shape(RoundedCornerShape(3.2.dp)),
        colors = ClickableSurfaceDefaults.colors(
            containerColor = if (selected) Color.White.copy(alpha = 0.14f) else Color.Transparent,
            contentColor = if (selected) Color.White else MenuText,
            focusedContainerColor = Color.White,
            focusedContentColor = Color.Black,
            pressedContainerColor = Color.White,
            pressedContentColor = Color.Black,
        ),
        scale = ClickableSurfaceDefaults.scale(focusedScale = 1f),
    ) {
        Row(Modifier.fillMaxHeight().padding(horizontal = MenuInset), verticalAlignment = Alignment.CenterVertically, content = content)
    }
}

@Composable
internal fun MenuLabel(text: String, icon: ImageVector? = null, detail: String = "") {
    if (icon != null) {
        Icon(icon, contentDescription = null, modifier = Modifier.size(16.8.dp))
        Spacer(Modifier.width(11.2.dp))
    }
    val style = NfType.Button.copy(fontSize = 14.4.sp)
    Text(text, style = style, maxLines = 1, overflow = TextOverflow.Ellipsis)
    if (detail.isNotEmpty()) {
        Spacer(Modifier.width(4.8.dp))
        Text(detail, style = style.copy(fontWeight = FontWeight.ExtraBold), maxLines = 1)
    }
}

/** Heading of an opened list. */
@Composable
internal fun ListTitle(text: String, modifier: Modifier = Modifier) {
    Text(
        text,
        style = textStyle(19.2.sp, 23.2.sp, FontWeight.ExtraBold),
        color = Color.White,
        maxLines = 1,
        modifier = modifier.padding(top = PageTop, bottom = 8.dp),
    )
}

/** One episode: the still with "S1:E2" and the watched [marks], then name, synopsis and length, time left or air date. */
@Composable
internal fun EpisodeRow(episode: EpisodeInfo, fallbackImage: String, marks: WatchMarks, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val language = LocalAppLanguage.current
    val s = strings()
    var focused by remember { mutableStateOf(false) }
    Surface(
        onClick = onClick,
        modifier = modifier.fillMaxWidth().height(EpisodeRowHeight).onFocusChanged { focused = it.isFocused },
        shape = ClickableSurfaceDefaults.shape(RectangleShape),
        colors = ClickableSurfaceDefaults.colors(
            containerColor = Color.Transparent,
            contentColor = Color.White,
            focusedContainerColor = Color.Transparent,
            focusedContentColor = Color.White,
            pressedContainerColor = Color.Transparent,
            pressedContentColor = Color.White,
        ),
        scale = ClickableSurfaceDefaults.scale(focusedScale = 1f),
    ) {
        Row(Modifier.fillMaxSize()) {
            EpisodeStill(episode, fallbackImage, marks, focused)
            Column(Modifier.weight(1f).padding(start = 19.2.dp, top = 4.8.dp)) {
                Text(
                    if (episode.hasRealName) episode.name else s.episodeN(episode.episodeNumber),
                    style = textStyle(15.2.sp, 18.4.sp, FontWeight.ExtraBold),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (episode.overview.isNotEmpty()) {
                    Text(
                        episode.overview,
                        style = textStyle(12.sp, 17.4.sp),
                        color = if (focused) NfColors.TextSoft else NfColors.Muted,
                        maxLines = 4,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.padding(top = 5.6.dp),
                    )
                }
                val meta = when {
                    isFuture(episode.airDate) -> s.airsOn(Formats.date(language, episode.airDate))
                    marks.minutesLeft != null -> s.timeLeft(Formats.duration(language, marks.minutesLeft))
                    episode.runtime > 0 -> Formats.duration(language, episode.runtime)
                    else -> ""
                }
                Text(meta, style = textStyle(12.sp, 14.5.sp), maxLines = 1, modifier = Modifier.padding(top = 5.6.dp))
            }
        }
    }
}

@Composable
private fun EpisodeStill(episode: EpisodeInfo, fallbackImage: String, marks: WatchMarks, focused: Boolean) {
    val s = detailStrings.current()
    val tagStyle = NfType.Caption.copy(fontWeight = FontWeight.ExtraBold)
    Box(Modifier.size(EpisodeStillWidth, EpisodeRowHeight).clip(StillShape).background(NfColors.Card)) {
        CardImage(
            core().imageUrl(episode.stillPath.ifEmpty { fallbackImage }, TmdbImages.W500),
            Modifier.fillMaxSize().alpha(if (marks.finished) 0.55f else 1f),
        )
        Text(
            Formats.episode(LocalAppLanguage.current, episode.seasonNumber, episode.episodeNumber),
            style = tagStyle,
            color = Color.White,
            modifier = Modifier
                .align(Alignment.BottomStart)
                .fillMaxWidth()
                .background(Brush.verticalGradient(listOf(Color.Transparent, Color.Black.copy(alpha = 0.8f))))
                .padding(start = 9.6.dp, end = 9.6.dp, top = 19.2.dp, bottom = 8.dp),
        )
        if (marks.last) {
            Text(
                s.lastWatched,
                style = tagStyle.copy(fontSize = 10.4.sp, lineHeight = 12.sp),
                color = Color.White,
                modifier = Modifier
                    .padding(8.dp)
                    .background(NfColors.Red, RoundedCornerShape(2.4.dp))
                    .padding(horizontal = 7.2.dp, vertical = 3.2.dp),
            )
        }
        if (marks.finished) {
            Box(
                Modifier.align(Alignment.TopEnd).padding(8.dp).size(22.4.dp).background(Color.White, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                Icon(Lucide.Check, contentDescription = s.watched, tint = Color.Black, modifier = Modifier.size(14.4.dp))
            }
        }
        if (marks.fraction > 0) ProgressBar(marks.fraction, Modifier.align(Alignment.BottomStart).fillMaxWidth())
        if (focused) Box(Modifier.fillMaxSize().border(Dimens.FocusBorder, NfColors.Focus, StillShape))
    }
}

@Composable
internal fun EpisodeSkeleton() {
    Box(Modifier.size(EpisodeStillWidth, EpisodeRowHeight).background(NfColors.Card, StillShape))
}
