import XCTest
@testable import Alma

/// Discord (flyingcrp): the "/" list could only be got rid of by deleting
/// the "/". A closed list stays closed while the same "/" is typed after,
/// and a fresh "/" opens it again.
final class ComposerSlashDismissTests: XCTestCase {
    func testOpensForASlashNobodyClosed() {
        let opened = ComposerTrigger.open(in: "/", closedSlash: nil)
        XCTAssertEqual(opened.trigger, .slash(query: "", start: 0))
        XCTAssertNil(opened.closedSlash)
    }

    func testClosedSlashStaysClosedWhileTypingOn() {
        XCTAssertNil(ComposerTrigger.open(in: "/", closedSlash: 0).trigger)
        let typed = ComposerTrigger.open(in: "/hello", closedSlash: 0)
        XCTAssertNil(typed.trigger)
        XCTAssertEqual(typed.closedSlash, 0)
    }

    func testDeletingTheSlashForgetsItSoAFreshOneOpens() {
        let cleared = ComposerTrigger.open(in: "", closedSlash: 0)
        XCTAssertNil(cleared.trigger)
        XCTAssertNil(cleared.closedSlash)
        XCTAssertEqual(ComposerTrigger.open(in: "/", closedSlash: cleared.closedSlash).trigger, .slash(query: "", start: 0))
    }

    func testANewSlashLaterInTheDraftOpens() {
        XCTAssertEqual(ComposerTrigger.open(in: "/x /", closedSlash: 0).trigger, .slash(query: "", start: 3))
    }

    func testAnAtRunIsNotAffected() {
        XCTAssertEqual(ComposerTrigger.open(in: "@ab", closedSlash: 0).trigger, .at(query: "ab", start: 0))
    }

    func testAClosedAtStaysClosedWhileTypingOn() {
        func read(_ text: String, _ closed: Int?, _ labels: [String] = []) -> (trigger: ComposerTrigger?, closedAt: Int?) {
            ComposerTrigger.openAt(ComposerTrigger.detect(in: text), closedAt: closed, labels: labels)
        }
        XCTAssertEqual(read("ask @al", nil).trigger, .at(query: "al", start: 4))
        var closed: Int? = 4
        for typed in ["ask @al", "ask @ali", "ask @alic", "ask @alic "] {
            let now = read(typed, closed)
            XCTAssertNil(now.trigger, typed)
            closed = now.closedAt
        }
        XCTAssertNil(read("ask ", closed).closedAt, "forgotten with the @")
        XCTAssertEqual(read("ask @al @", closed).trigger, .at(query: "", start: 8))
        // A picked reference opens nothing, until its label is cut short.
        let picked = read("ask @main.go ", 4, ["main.go"])
        XCTAssertNil(picked.trigger)
        XCTAssertEqual(read("ask @main.g", picked.closedAt).trigger, .at(query: "main.g", start: 4))
    }

    func testAgentSlashQuery() {
        XCTAssertEqual(AgentCommand.slashQuery("/"), "")
        XCTAssertEqual(AgentCommand.slashQuery("/comp"), "comp")
        XCTAssertNil(AgentCommand.slashQuery(""))
        XCTAssertNil(AgentCommand.slashQuery("/compact now"))
    }

    func testRoomBotMentionsMatchFilterAndInsert() throws {
        let roomJSON = try JSONDecoder().decode(JSONValue.self, from: Data(#"""
        {
          "threadId": "room-1",
          "title": "Design Room",
          "members": [
            {"botId": "b1", "slug": "writer", "name": "Editorial Bot", "role": "member", "enabled": true},
            {"botId": "b2", "slug": "coder", "name": "Code Buddy", "role": "member", "enabled": true},
            {"botId": "b3", "slug": "off", "name": "Disabled Bot", "role": "member", "enabled": false},
            {"botId": "b4", "slug": "quiet", "name": "Muted Bot", "role": "member", "enabled": true, "muted": true},
            {"botId": "b5", "slug": "paused-profile", "name": "Profile Off", "role": "member"}
          ]
        }
        """#.utf8))
        let room = try XCTUnwrap(BotRoom(roomJSON))
        let bots = ([
            .object(["id": "b1", "slug": "writer", "name": "Editorial Bot", "model": "p1:opus", "enabled": true]),
            .object(["id": "b5", "slug": "paused-profile", "name": "Profile Off", "enabled": false]),
        ] as [JSONValue]).compactMap(BotProfile.init)
        let models = ([
            .object(["providerId": "p1", "id": "opus", "name": "Claude Opus"]),
            .object(["providerId": "p2", "id": "gpt", "name": "GPT-5"]),
        ] as [JSONValue]).compactMap(ModelInfo.init)

        let all = ComposerRoomBots.matching(query: "", room: room, bots: bots, roomModel: nil, fallbackModel: "p2:gpt", models: models)
        XCTAssertEqual(all.map(\.slug), ["writer", "coder"])
        XCTAssertEqual(all[0].title, "Editorial Bot")
        XCTAssertEqual(all[0].subtitle, "@writer · Alma · Claude Opus")
        XCTAssertEqual(all[1].subtitle, "@coder · Alma · GPT-5")

        let byName = ComposerRoomBots.matching(query: "edit", room: room, bots: bots, roomModel: nil, fallbackModel: nil, models: models)
        XCTAssertEqual(byName.map(\.slug), ["writer"])

        let bySlug = ComposerRoomBots.matching(query: "COD", room: room, bots: bots, roomModel: nil, fallbackModel: nil, models: models)
        XCTAssertEqual(bySlug.map(\.slug), ["coder"])

        XCTAssertTrue(ComposerRoomBots.matching(query: "", room: nil, bots: bots, roomModel: nil, fallbackModel: nil, models: models).isEmpty)

        // Replacing an active @query in the middle of a draft keeps surrounding text cleanly joined.
        let run = ComposerTrigger.at(query: "wr", start: 4)
        let mid = ComposerRoomBots.insert("writer", into: "ask @wr to check", trigger: run)
        XCTAssertEqual(mid.head, "ask @writer ")
        XCTAssertEqual(mid.tail, " to check")
        XCTAssertEqual(ComposerTrigger.join(mid.head, mid.tail), "ask @writer to check")

        // Inserting from a member chip tap with no active @ trigger adds a space only when needed.
        XCTAssertEqual(ComposerRoomBots.insert("writer", into: "", trigger: nil).head, "@writer ")
        XCTAssertEqual(ComposerRoomBots.insert("writer", into: "hi", trigger: nil).head, "hi @writer ")
        XCTAssertEqual(ComposerRoomBots.insert("writer", into: "hi ", trigger: nil).head, "hi @writer ")
    }

    func testCompletedRoomBotMentionClosesAtPicker() {
        let slugs = ["writer", "writer-pro"]
        func read(_ text: String, _ closed: Int? = nil) -> (trigger: ComposerTrigger?, closedAt: Int?) {
            ComposerTrigger.openAt(ComposerTrigger.detect(in: text), closedAt: closed, labels: [], botSlugs: slugs)
        }
        // Typing the full slug without trailing space keeps the picker open (writer-pro still matches).
        XCTAssertEqual(read("@writer").trigger, .at(query: "writer", start: 0))
        // Once followed by a space (picked or typed), the picker closes and stays closed while typing on.
        XCTAssertNil(read("@writer ").trigger)
        XCTAssertNil(read("@Writer please review").trigger)
        // A second @ opens the picker again for another bot.
        XCTAssertEqual(read("@writer hi @").trigger, .at(query: "", start: 11))
        XCTAssertEqual(read("@writer hi @wr").trigger, .at(query: "wr", start: 11))
    }
}
