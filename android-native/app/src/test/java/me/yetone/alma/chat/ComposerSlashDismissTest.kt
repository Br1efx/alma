package me.yetone.alma.chat

import me.yetone.alma.personal.BotProfile
import me.yetone.alma.personal.BotRoom
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Discord (flyingcrp): the "/" list could only be got rid of by deleting
 * the "/". A closed list stays closed while the same "/" is typed after,
 * and a fresh "/" opens it again. As on iOS (ComposerSlashDismissTests).
 */
class ComposerSlashDismissTest {
    @Test fun opensForASlashNobodyClosed() {
        val (trigger, closed) = ComposerTrigger.open("/", null)
        assertEquals(ComposerTrigger.Slash("", 0), trigger)
        assertNull(closed)
    }

    @Test fun closedSlashStaysClosedWhileTypingOn() {
        assertNull(ComposerTrigger.open("/", 0).first)
        val (trigger, closed) = ComposerTrigger.open("/hello", 0)
        assertNull(trigger)
        assertEquals(0, closed)
    }

    @Test fun deletingTheSlashForgetsItSoAFreshOneOpens() {
        val (trigger, closed) = ComposerTrigger.open("", 0)
        assertNull(trigger)
        assertNull(closed)
        assertEquals(ComposerTrigger.Slash("", 0), ComposerTrigger.open("/", closed).first)
    }

    @Test fun aNewSlashLaterInTheDraftOpens() {
        assertEquals(ComposerTrigger.Slash("", 3), ComposerTrigger.open("/x /", 0).first)
    }

    @Test fun anAtRunIsNotAffected() {
        assertEquals(ComposerTrigger.At("ab", 0), ComposerTrigger.open("@ab", 0).first)
    }

    @Test fun aClosedAtStaysClosedWhileTypingOn() {
        fun read(text: String, closed: Int?, labels: List<String> = emptyList()) =
            ComposerTrigger.openAt(ComposerTrigger.detect(text), closed, labels)
        assertEquals(ComposerTrigger.At("al", 4), read("ask @al", null).first)
        var closed: Int? = 4
        for (typed in listOf("ask @al", "ask @ali", "ask @alic", "ask @alic ")) {
            val now = read(typed, closed)
            assertNull(typed, now.first)
            closed = now.second
        }
        assertNull("forgotten with the @", read("ask ", closed).second)
        assertEquals(ComposerTrigger.At("", 8), read("ask @al @", closed).first)
        // A picked reference opens nothing, until its label is cut short.
        val picked = read("ask @main.go ", 4, listOf("main.go"))
        assertNull(picked.first)
        assertEquals(ComposerTrigger.At("main.g", 4), read("ask @main.g", picked.second).first)
    }

    @Test fun roomBotMentionsMatchFilterAndInsert() {
        val room = BotRoom.from(
            JsonValue.of(
                "threadId" to "room-1",
                "title" to "Design Room",
                "members" to listOf(
                    JsonValue.of("botId" to "b1", "slug" to "writer", "name" to "Editorial Bot", "role" to "member", "enabled" to true),
                    JsonValue.of("botId" to "b2", "slug" to "coder", "name" to "Code Buddy", "role" to "member", "enabled" to true),
                    JsonValue.of("botId" to "b3", "slug" to "off", "name" to "Disabled Bot", "role" to "member", "enabled" to false),
                    JsonValue.of("botId" to "b4", "slug" to "paused-profile", "name" to "Profile Off", "role" to "member"),
                ),
            ),
        )!!
        val bots = listOfNotNull(
            BotProfile.from(JsonValue.of("id" to "b1", "slug" to "writer", "name" to "Editorial Bot", "model" to "p1:opus", "enabled" to true)),
            BotProfile.from(JsonValue.of("id" to "b4", "slug" to "paused-profile", "name" to "Profile Off", "enabled" to false)),
        )
        val models = listOfNotNull(
            ModelInfo.from(JsonValue.of("providerId" to "p1", "id" to "opus", "name" to "Claude Opus")),
            ModelInfo.from(JsonValue.of("providerId" to "p2", "id" to "gpt", "name" to "GPT-5")),
        )

        val all = ComposerRoomBots.matching("", room, bots, roomModel = null, fallbackModel = "p2:gpt", models = models)
        assertEquals(listOf("writer", "coder"), all.map { it.slug })
        assertEquals("Editorial Bot", all[0].title)
        assertEquals("@writer · Alma · Claude Opus", all[0].subtitle)
        assertEquals("@coder · Alma · GPT-5", all[1].subtitle)

        val byName = ComposerRoomBots.matching("edit", room, bots, roomModel = null, fallbackModel = null, models = models)
        assertEquals(listOf("writer"), byName.map { it.slug })

        val bySlug = ComposerRoomBots.matching("COD", room, bots, roomModel = null, fallbackModel = null, models = models)
        assertEquals(listOf("coder"), bySlug.map { it.slug })

        assertTrue(ComposerRoomBots.matching("", null, bots, roomModel = null, fallbackModel = null, models = models).isEmpty())

        // Replacing an active @query in the middle of a draft keeps surrounding text cleanly joined.
        val run = ComposerTrigger.At("wr", 4)
        val (head, tail) = ComposerRoomBots.insert("writer", "ask @wr to check", run)
        assertEquals("ask @writer ", head)
        assertEquals(" to check", tail)
        assertEquals("ask @writer to check", ComposerTrigger.join(head, tail))

        // Inserting from a member chip tap with no active @ trigger adds a space only when needed.
        assertEquals("@writer ", ComposerRoomBots.insert("writer", "", null).first)
        assertEquals("hi @writer ", ComposerRoomBots.insert("writer", "hi", null).first)
        assertEquals("hi @writer ", ComposerRoomBots.insert("writer", "hi ", null).first)
    }

    @Test fun completedRoomBotMentionClosesAtPicker() {
        val slugs = listOf("writer", "writer-pro")
        fun read(text: String, closed: Int? = null) =
            ComposerTrigger.openAt(ComposerTrigger.detect(text), closed, emptyList(), botSlugs = slugs)
        // Typing the full slug without trailing space keeps the picker open (writer-pro still matches).
        assertEquals(ComposerTrigger.At("writer", 0), read("@writer").first)
        // Once followed by a space (picked or typed), the picker closes and stays closed while typing on.
        assertNull(read("@writer ").first)
        assertNull(read("@Writer please review").first)
        // A second @ opens the picker again for another bot.
        assertEquals(ComposerTrigger.At("", 11), read("@writer hi @").first)
        assertEquals(ComposerTrigger.At("wr", 11), read("@writer hi @wr").first)
    }
}
