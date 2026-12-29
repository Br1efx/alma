package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.math.abs

/** Parity with desktop's `d1_image_slices_test.go` and `MessagePictures` join contract. */
class AttachmentImageSlicesTest {
    private fun near(a: Double, b: Double) = abs(a - b) < 0.01

    @Test fun normalPhotosGoWholeAtMaxPixels() {
        assertEquals(
            listOf(AttachmentImage.SlicePlan(0.0, 0.0, 4032.0, 3024.0, 1600, 1200)),
            AttachmentImage.planSlices(4032, 3024),
        )
        assertEquals(
            listOf(AttachmentImage.SlicePlan(0.0, 0.0, 1170.0, 2532.0, 739, 1600)),
            AttachmentImage.planSlices(1170, 2532),
        )
        assertEquals(
            listOf(AttachmentImage.SlicePlan(0.0, 0.0, 1080.0, 2400.0, 720, 1600)),
            AttachmentImage.planSlices(1080, 2400),
        )
        assertEquals(
            listOf(AttachmentImage.SlicePlan(0.0, 0.0, 800.0, 600.0, 800, 600)),
            AttachmentImage.planSlices(800, 600),
        )
        assertEquals(
            listOf(AttachmentImage.SlicePlan(0.0, 0.0, 600.0, 1400.0, 600, 1400)),
            AttachmentImage.planSlices(600, 1400),
        )
        assertEquals(1, AttachmentImage.planSlices(1000, 1400).size)
        // Strips within desktop's whole limits stay whole.
        assertEquals(1, AttachmentImage.planSlices(1600, 200).size)
        assertEquals(1, AttachmentImage.planSlices(400, 2000).size)
        assertEquals(1, AttachmentImage.planSlices(2880, 300).size)
        assertEquals(1, AttachmentImage.planSlices(4000, 1000).size)
    }

    @Test fun scrollingScreenshotsSliceWithOverlap() {
        val phone = AttachmentImage.planSlices(1080, 6400)
        assertEquals(5, phone.size)
        assertEquals(0.0, phone.first().sy, 0.0)
        assertTrue(near(phone.last().sy + phone.last().sh, 6400.0))
        for ((i, s) in phone.withIndex()) {
            assertEquals(1024, s.width)
            assertEquals(1536, s.height)
            assertEquals(0.0, s.sx, 0.0)
            assertEquals(1080.0, s.sw, 0.0)
            if (i > 0) assertTrue("slice $i must overlap previous", s.sy < phone[i - 1].sy + phone[i - 1].sh)
        }

        val tall = AttachmentImage.planSlices(1170, 10000)
        assertTrue(tall.size in 2..AttachmentImage.sliceMax)
        assertEquals(0.0, tall.first().sy, 0.0)
        assertTrue(near(tall.last().sy + tall.last().sh, 10000.0))
        for ((i, s) in tall.withIndex()) {
            assertEquals(1024, s.width)
            assertEquals(1536, s.height)
            assertEquals(0.0, s.sx, 0.0)
            assertEquals(1170.0, s.sw, 0.0)
            if (i > 0) assertTrue(s.sy < tall[i - 1].sy + tall[i - 1].sh)
        }
    }

    @Test fun panoramasAndExtremeLengthsRespectLimits() {
        val pano = AttachmentImage.planSlices(9000, 800)
        assertTrue(pano.size in 2..AttachmentImage.sliceMax)
        assertTrue(near(pano.last().sx + pano.last().sw, 9000.0))
        for (s in pano) {
            assertEquals(1536, s.width)
            assertEquals(800, s.height)
            assertEquals(0.0, s.sy, 0.0)
        }

        for (h in listOf(29000, 49000, 60000)) {
            val s = AttachmentImage.planSlices(1080, h)
            assertEquals("height $h should cap at 8 slices", AttachmentImage.sliceMax, s.size)
            assertTrue(near(s.last().sy + s.last().sh, h.toDouble()))
            assertTrue(s.first().width < 1024)
            assertEquals(1536, s.first().height)
        }

        for ((w, h) in listOf(4001 to 1000, 5120 to 1440, 300 to 4000, 1170 to 3000)) {
            assertTrue("${w}x$h must slice", AttachmentImage.planSlices(w, h).size >= 2)
        }
        assertTrue(AttachmentImage.planSlices(0, 100).isEmpty())
        assertTrue(AttachmentImage.planSlices(100, 0).isEmpty())
        assertTrue(AttachmentImage.planSlices(-10, 5000).isEmpty())
    }

    @Test fun cropRectsStayInBoundsForFullAndPrescaledDecodes() {
        val plan = AttachmentImage.planSlices(1080, 6400)
        val full = plan.map { AttachmentImage.sliceCropRect(it, 1080, 6400, 1080, 6400) }
        assertEquals(0, full.first().top)
        assertEquals(6400, full.last().bottom)
        for (r in full) {
            assertEquals(0, r.left)
            assertEquals(1080, r.right)
            assertTrue(r.bottom > r.top)
        }

        val extreme = AttachmentImage.planSlices(1080, 60000)
        val scaled = extreme.map { AttachmentImage.sliceCropRect(it, 1080, 60000, 213, 11840) }
        assertEquals(0, scaled.first().top)
        assertEquals(11840, scaled.last().bottom)
        for ((i, r) in scaled.withIndex()) {
            assertEquals(0, r.left)
            assertEquals(213, r.right)
            assertTrue(r.top in 0 until 11840)
            assertTrue(r.bottom in (r.top + 1)..11840)
            if (i > 0) assertTrue(r.top < scaled[i - 1].bottom)
        }
    }

    @Test fun sliceNamesMatchGalleryJoinAndMessagePictures() {
        assertEquals("shot (2 of 3).jpg", AttachmentImage.sliceName("shot.png", 1, 3, "image/jpeg"))
        assertEquals("image (1 of 2).jpg", AttachmentImage.sliceName(".png", 0, 2, ""))
        assertEquals("image (1 of 2).jpg", AttachmentImage.sliceName("", 0, 2))
        assertEquals("logo (1 of 2).png", AttachmentImage.sliceName("logo.png", 0, 2, "image/png"))
        assertEquals("my.long.shot (3 of 5).jpg", AttachmentImage.sliceName("my.long.shot.png", 2, 5))

        val cache = "http://localhost:23001/api/gallery/cache/"
        val parts = (0 until 5).map { i ->
            val name = AttachmentImage.sliceName("photo-1.jpg", i, 5)
            Part.from(
                JsonValue.parse("""{"type":"file","filename":"$name","mediaType":"image/jpeg","url":"${cache}att-$i.jpg"}""")!!,
                i,
            )
        }
        val shown = messagePictures(parts)
        assertEquals(1, shown.size)
        assertEquals(cache + "joined/att-0.jpg,att-1.jpg,att-2.jpg,att-3.jpg,att-4.jpg", shown[0].url)
        assertEquals(5, shown[0].parts.size)
    }

    @Test fun groupSlicedFilesFoldsCompleteRunsOnly() {
        fun img(name: String) = FileAttachment("image/jpeg", "data:image/jpeg;base64,AA==", name)
        val input = listOf(
            img("cat.jpg"),
            img("photo-1 (1 of 3).jpg"),
            img("photo-1 (2 of 3).jpg"),
            img("photo-1 (3 of 3).jpg"),
            img("broken (1 of 2).jpg"),
            img("other (2 of 2).jpg"),
            FileAttachment("application/pdf", "data:application/pdf;base64,AA==", "doc (1 of 2).jpg"),
            FileAttachment("application/pdf", "data:application/pdf;base64,AA==", "doc (2 of 2).jpg"),
        )
        val grouped = AttachmentImage.groupSlicedFiles(input)
        assertEquals(listOf(1, 3, 1, 1, 1, 1), grouped.map { it.size })
        assertEquals(
            listOf("photo-1 (1 of 3).jpg", "photo-1 (2 of 3).jpg", "photo-1 (3 of 3).jpg"),
            grouped[1].map { it.filename },
        )

        val chip = ComposerAttachment(
            ComposerAttachment.Kind.Image(null),
            grouped[1].first().dataURL,
            "image/jpeg",
            "photo-1.jpg",
            grouped[1],
        )
        assertEquals(grouped[1], chip.outgoingFiles())
    }
}
