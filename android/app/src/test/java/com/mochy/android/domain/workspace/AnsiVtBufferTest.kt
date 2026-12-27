package com.mochy.android.domain.workspace

import java.nio.charset.StandardCharsets
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AnsiVtBufferTest {

    @Test
    fun cursorMovementAndEraseSequencesMutateGridAccurately() {
        val vt = AnsiVtBuffer(initialCols = 20, initialRows = 5)
        vt.feedText("Hello World")
        assertEquals("Hello World", vt.lineText(0))

        // Move cursor to line 1 col 7 (1-indexed CUP) and overwrite + erase to end of line.
        vt.feedText("\u001B[1;7HMochy\u001B[K")
        assertEquals("Hello Mochy", vt.lineText(0))

        // CUD down 2 lines, CHA column 3, write text, then CUB back 2 and overwrite.
        vt.feedText("\u001B[2B\u001B[3GABCD\u001B[2DXY")
        assertEquals("  ABXY", vt.lineText(2))
        assertEquals(2, vt.cursorRow)
        assertEquals(6, vt.cursorCol)
    }

    @Test
    fun sgrParsesAnsi16Indexed256And24BitTrueColorAttributes() {
        val vt = AnsiVtBuffer(initialCols = 20, initialRows = 4)
        vt.feedText("\u001B[1;3;4;7;31;104mA\u001B[0m")
        val cellA = vt.cellAt(0, 0)
        assertEquals("A", cellA.text)
        assertTrue(cellA.style.bold)
        assertTrue(cellA.style.italic)
        assertTrue(cellA.style.underline)
        assertTrue(cellA.style.inverse)
        assertEquals(TerminalColor.Ansi16(1), cellA.style.foreground)
        assertEquals(TerminalColor.Ansi16(12), cellA.style.background)

        // 256-color fg (208) + 24-bit TrueColor bg (18, 52, 86), then reset.
        vt.feedText("\u001B[38;5;208;48;2;18;52;86mB\u001B[mC")
        val cellB = vt.cellAt(0, 1)
        val fg256 = cellB.style.foreground as TerminalColor.Indexed256
        assertEquals(208, fg256.index)
        assertEquals(0xFF8700, fg256.toRgb24())

        val bgTrue = cellB.style.background as TerminalColor.TrueColor
        assertEquals(0x123456, bgTrue.rgb24)

        val cellC = vt.cellAt(0, 2)
        assertEquals(TerminalColor.Default, cellC.style.foreground)
        assertEquals(TerminalColor.Default, cellC.style.background)
        assertFalse(cellC.style.bold)
    }

    @Test
    fun alternateScreenBufferIsolatesFullScreenAppsAndRestoresPrimaryScreenAndCursor() {
        val vt = AnsiVtBuffer(initialCols = 24, initialRows = 4)
        vt.feedText("prompt$ vim notes.md")
        val savedCol = vt.cursorCol
        assertFalse(vt.isAlternateScreen)

        // Enter ?1049h alternate screen, draw full-screen editor UI, then exit ?1049l.
        vt.feedText("\u001B[?1049h\u001B[2J\u001B[1;1H~ VIM BUFFER ~\u001B[4;1H-- INSERT --")
        assertTrue(vt.isAlternateScreen)
        assertEquals("~ VIM BUFFER ~", vt.lineText(0))
        assertEquals("-- INSERT --", vt.lineText(3))

        vt.feedText("\u001B[?1049l")
        assertFalse(vt.isAlternateScreen)
        assertEquals("prompt$ vim notes.md", vt.lineText(0))
        assertEquals("", vt.lineText(3))
        assertEquals(0, vt.cursorRow)
        assertEquals(savedCol, vt.cursorCol)
    }

    @Test
    fun streamingUtf8SplitAcrossFramesWideCjkScrollbackOscFilterAndResizeWorkCleanly() {
        val vt = AnsiVtBuffer(initialCols = 16, initialRows = 3, maxScrollbackLines = 10)

        // Split multi-byte UTF-8 "中文" + OSC 52 clipboard injection + CSI escape across 1-byte frames!
        val payload = "\u001B]52;c;SGVsbG8=\u0007中文OK\r\nLine2\r\nLine3\r\nLine4"
            .toByteArray(StandardCharsets.UTF_8)
        for (i in payload.indices) {
            vt.feedBytes(payload, offset = i, length = 1)
        }

        // First line scrolled into scrollback; wide CJK characters occupy 2 columns each.
        assertEquals(1, vt.scrollbackLineCount)
        val scrolled = vt.scrollbackLine(0)
        assertEquals("中", scrolled[0].text)
        assertEquals(2, scrolled[0].width)
        assertTrue(scrolled[1].isWideContinuation)
        assertEquals("文", scrolled[2].text)

        assertEquals("Line2", vt.lineText(0))
        assertEquals("Line3", vt.lineText(1))
        assertEquals("Line4", vt.lineText(2))

        vt.resize(newCols = 12, newRows = 2)
        assertEquals(12, vt.cols)
        assertEquals(2, vt.rows)
        assertEquals("Line3", vt.lineText(0))
        assertEquals("Line4", vt.lineText(1))

        val decodedReady = TerminalProtocolCodec.decodeControlFrame("""{"type":"ready"}""")
        assertEquals(TerminalControlFrame.Ready, decodedReady)
        val decodedExit = TerminalProtocolCodec.decodeControlFrame("""{"type":"exit","exitCode":130}""")
        assertEquals(TerminalControlFrame.Exit(130), decodedExit)
    }
}
