package com.nextflix.tv.feature.subtitles

import org.junit.Assert.assertEquals
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test

/** Same cases as webOS player/cueSwitch.test.mjs. */
class CueSwitchTest {
    private data class Shown(val text: String, val from: Double, val to: Double)

    /** A line of 3 s every 4 s: "l0" 0-3, "l1" 4-7, ... */
    private fun lines(shift: Double = 0.0) = List(60) { Cue(it * 4 + shift, it * 4 + 3 + shift, "l$it") }

    private fun texts(l: CueFeed.Lines) = l.shown.map { it.text }

    /** Plays from [from] to [to] (0.1 s steps), the proven list from [at] on; what showed. */
    private fun play(old: List<Cue>, proven: List<Cue>, at: Double, to: Double, from: Double = 0.0): List<Shown> {
        val feed = CueFeed()
        val out = ArrayList<Shown>()
        var last = ""
        var i = 0
        while (from + i * 0.1 < to) {
            val t = Math.round((from + i * 0.1) * 100) / 100.0
            val text = texts(feed.at("a", if (t < at) old else proven, t >= at, t)).joinToString("+")
            if (text != last) {
                if (last.isNotEmpty()) out[out.lastIndex] = out.last().copy(to = t)
                if (text.isNotEmpty()) out.add(Shown(text, t, to))
                last = text
            }
            i++
        }
        return out
    }

    private fun once(out: List<Shown>) = assertEquals(out.map { it.text }.distinct(), out.map { it.text })

    @Test
    fun aSmallMoveKeepsTheLineOnScreenToItsProvenEnd() {
        val out = play(lines(), lines(0.4), 21.5, 40.0)
        assertEquals(List(10) { "l$it" }, out.map { it.text })
        assertEquals(Shown("l5", 20.0, 23.4), out[5])
        assertEquals(Shown("l6", 24.4, 27.4), out[6])
    }

    @Test
    fun shownLinesDoNotComeAgainWhenTheSubtitleWasEarly() {
        val out = play(lines(), lines(5.0), 21.5, 45.0)
        once(out)
        assertEquals(Shown("l5", 20.0, 23.0), out[5])
        assertEquals(Shown("l6", 29.0, 32.0), out[6])
    }

    @Test
    fun theNextLineWaitsForTheOneOnScreenWhenTheSubtitleWasLate() {
        val out = play(lines(5.0), lines(), 26.0, 45.0)
        once(out)
        assertEquals(Shown("l5", 25.0, 28.0), out[5])
        assertEquals(Shown("l7", 28.0, 31.0), out[6])
        val late = play(
            listOf(Cue(10.0, 13.0, "a"), Cue(20.0, 21.0, "z")),
            listOf(Cue(5.0, 8.0, "a"), Cue(12.0, 15.0, "b"), Cue(17.0, 18.0, "z")),
            11.0,
            25.0,
        )
        assertEquals(listOf(Shown("a", 10.0, 13.0), Shown("b", 13.0, 15.0), Shown("z", 17.0, 18.0)), late)
    }

    @Test
    fun aShortLineShowsBesideTheHeldOneAndAMissingOneGoesAtOnce() {
        val beside = play(listOf(Cue(10.0, 14.0, "a")), listOf(Cue(5.0, 9.0, "a"), Cue(12.0, 13.0, "b")), 11.0, 20.0)
        assertEquals(listOf("a", "a+b", "a"), beside.map { it.text })
        val gone = play(listOf(Cue(10.0, 14.0, "a")), listOf(Cue(16.0, 18.0, "b")), 11.0, 20.0)
        assertEquals(listOf(Shown("a", 10.0, 11.0), Shown("b", 16.0, 18.0)), gone)
    }

    @Test
    fun movesOf1And5And20SecondsLeaveNoLongGapAndSkipOnlyLinesJustShown() {
        for (shift in listOf(1.0, 5.0, 20.0, -1.0, -5.0, -20.0)) {
            for (step in 0 until 8) {
                val at = 41 + step * 0.5
                val proven = lines(shift)
                val out = play(lines(), proven, at, 90.0)
                val name = "$shift s, switched at $at: $out"
                // The longest gap: under 3 s, the skipped line's own 3 s and its pause of 1 s
                out.filter { it.to >= at }.zipWithNext { a, b -> assertTrue(name, b.from - a.to < 3 + 3 + 1) }
                // A proven line is missing only when it was on screen less than 3 s before it (or its time ran out behind the held line)
                val held = out.firstOrNull { it.from < at && it.to >= at }
                for (n in proven.filter { it.start >= at && it.end < 90 }) {
                    if (out.any { n.text in it.text.split("+") && it.from >= n.start - 0.05 && it.from < n.end }) continue
                    val was = out.firstOrNull { it.text == n.text && it.from < at }
                    assertTrue("${n.text} missing, $name", (was != null && n.start < was.to + 3.05) || (held != null && n.end < held.to + 1))
                }
            }
        }
    }

    @Test
    fun linesShownLongAgoComeAgainAtTheirProvenTime() {
        val out = play(lines(), lines(20.0), 41.5, 60.0)
        assertEquals(listOf(Shown("l10", 40.0, 43.0), Shown("l6", 44.0, 47.0), Shown("l7", 48.0, 51.0)), out.subList(10, 13))
        // The limit: back 3 s after it left the screen
        val old = listOf(Cue(10.0, 12.0, "a"), Cue(30.0, 32.0, "z"))
        fun at(shift: Double) = play(old, old.map { Cue(it.start + shift, it.end + shift, it.text) }, 13.0, 29.0)
        assertEquals(listOf(Shown("a", 10.0, 12.0)), at(4.9))
        assertEquals(listOf(Shown("a", 10.0, 12.0), Shown("a", 15.0, 17.0)), at(5.0))
    }

    @Test
    fun aLineSaidMoreThanOnceIsMatchedAtItsMovedPlaceOnly() {
        val old = listOf(Cue(10.0, 11.0, "Yes."), Cue(14.0, 15.0, "Yes."), Cue(18.0, 19.0, "other"), Cue(30.0, 31.0, "Yes."))
        val next = old.map { Cue(it.start + 3, it.end + 3, it.text) }
        assertEquals(listOf(21.0, 33.0), CueSwitch.switch(old, next, old.take(2), 15.5).list.map { it.start })
    }

    @Test
    fun linesBeforeASeekCountAsNotShown() {
        val out = play(lines(), lines(5.0), 21.5, 33.0, from = 20.0)
        assertEquals(listOf(Shown("l5", 20.0, 23.0), Shown("l4", 23.0, 24.0), Shown("l6", 29.0, 32.0)), out)
        // A seek back after the switch: the proven list as it is
        val feed = CueFeed()
        val old = lines()
        val proven = lines(5.0)
        for (i in 0 until 20) feed.at("a", old, false, 19.5 + i * 0.1)
        assertEquals(listOf("l5"), texts(feed.at("a", proven, true, 21.5)))
        assertEquals(listOf("l1"), texts(feed.at("a", proven, true, 9.5)))
        assertSame(proven, feed.at("a", proven, true, 9.6).list)
    }

    @Test
    fun anotherSubtitleAnUnprovenAnswerAndAFirstOneAreTakenAsTheyAre() {
        val old = lines()
        val next = lines(5.0)
        val feed = CueFeed()
        feed.at("a", old, false, 21.0)
        assertSame(next, feed.at("a", next, false, 21.1).list)
        feed.at("a", old, false, 21.2)
        assertSame(next, feed.at("b", next, true, 21.3).list)
        assertSame(next, CueFeed().at("a", next, true, 21.0).list)
    }
}
