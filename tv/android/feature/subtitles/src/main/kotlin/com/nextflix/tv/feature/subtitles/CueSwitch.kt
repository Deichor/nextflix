package com.nextflix.tv.feature.subtitles

import kotlin.math.abs

/**
 * The move from the shown lines to the proven ones without a jump: the line on screen stays until its end, a line
 * just shown does not come again (webOS player/cueSwitch.ts, same as the web player).
 */
object CueSwitch {
    /** [list]: what to show; it differs from the new lines until [until]. */
    data class Swap(val list: List<Cue>, val until: Double)

    /** Lines this close to the switch tell how far the new timing moves them. */
    private const val SHIFT_WINDOW_S = 60.0

    /** A text that comes more than once is the same line only this close to its moved place. */
    private const val MATCH_S = 2.0

    /** A shown line whose proven start comes this long after it left the screen shows again, at its right time. */
    private const val REPEAT_AFTER_S = 3.0

    /** A line that waits for the held one shows at least this long. */
    private const val MIN_SHOW_S = 1.0

    /** Cues by text, null for a text that comes more than once. */
    private fun byText(cues: List<Cue>): Map<String, Cue?> {
        val m = HashMap<String, Cue?>()
        for (c in cues) m[c.text] = if (c.text in m) null else c
        return m
    }

    /** The list to show from [t] on when [next] replaces [prev]; [seen]: the cues of [prev] on screen since the last seek. */
    fun switch(prev: List<Cue>, next: List<Cue>, seen: Collection<Cue>, t: Double): Swap {
        val was = byText(prev)
        val now = byText(next)
        val moves = prev
            .filter { abs(it.start - t) <= SHIFT_WINDOW_S && was[it.text] != null }
            .mapNotNull { c -> now[c.text]?.let { it.start - c.start } }
            .sorted()
        val shift = if (moves.isEmpty()) 0.0 else moves[moves.size shr 1]
        fun sameLine(c: Cue): Cue? {
            val only = now[c.text]
            if (only != null && was[c.text] != null) return only
            val at = c.start + shift
            return next.filter { it.text == c.text && abs(it.start - at) <= MATCH_S }.minByOrNull { abs(it.start - at) }
        }

        val shown = HashSet<Cue>()
        val list = ArrayList<Cue>(next.size)
        // The other lines wait until here
        var free = t
        var until = t
        for (c in seen) {
            val n = sameLine(c) ?: continue
            if (n.start < c.end + REPEAT_AFTER_S) {
                shown.add(n)
                until = maxOf(until, n.end)
            }
            if (c.start > t || c.end <= t) continue
            val goesOn = n.end > t && n.start <= c.end
            list.add(Cue(c.start, if (goesOn) n.end else c.end, c.text))
            free = maxOf(free, if (goesOn) n.start else c.end)
        }
        for (n in next) {
            when {
                n in shown -> Unit
                n.end <= t || n.start >= free -> list.add(n)
                n.end - free >= MIN_SHOW_S -> list.add(n.copy(start = free))
                // Too short to wait: beside the held line, or left out when its time already ran
                n.start > t -> list.add(n)
            }
        }
        list.sortBy { it.start }
        return Swap(list, maxOf(until, free))
    }
}

/** The lines of one overlay over time. */
class CueFeed {
    /** The [list] that counts at a time and its cues showing then. */
    data class Lines(val list: List<Cue>, val shown: List<Cue>)

    private var track: String? = null
    private var cues: List<Cue> = emptyList()
    private val seen = LinkedHashSet<Cue>()
    private var swap: CueSwitch.Swap? = null
    private var t = Double.NaN

    /** [track]: the subtitle's id; [proven]: [cues] are its proven lines. */
    fun at(track: String?, cues: List<Cue>, proven: Boolean, t: Double): Lines {
        if (track != this.track || t < this.t - JUMP_BACK_S || t > this.t + JUMP_AHEAD_S) {
            seen.clear()
            swap = null
        }
        if (cues !== this.cues) swap = if (proven && seen.isNotEmpty()) CueSwitch.switch(this.cues, cues, seen, t) else null
        this.track = track
        this.cues = cues
        this.t = t
        if (swap?.let { t >= it.until } == true) swap = null
        val list = swap?.list ?: cues
        val shown = CueLookup.active(list, t)
        seen.addAll(shown)
        return Lines(list, shown)
    }

    private companion object {
        // A step of the position beyond these is a seek: the lines before it count as not shown
        const val JUMP_BACK_S = 1.0
        const val JUMP_AHEAD_S = 2.0
    }
}
