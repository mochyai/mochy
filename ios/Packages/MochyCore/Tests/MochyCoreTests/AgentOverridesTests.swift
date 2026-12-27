import Foundation
import XCTest
@testable import MochyCore

final class AgentOverridesTests: XCTestCase {
    func testPresetOverridesWireKeysMatchSharedFixture() throws {
        let data = try FixtureLoader.loadData("internal/agent/domain/testdata/run-overrides.json")
        let expectedKeys = try JSONDecoder().decode([String].self, from: data)
        XCTAssertEqual(PresetOverrides.wireKeys, expectedKeys)

        let full = PresetOverrides(
            model: "mdl_1",
            thinking: "high",
            tools: ["bash"],
            skills: ["pdf"],
            imageModel: "img_1"
        )
        let encoded = try JSONEncoder().encode(full)
        let jsonObject = try XCTUnwrap(JSONSerialization.jsonObject(with: encoded) as? [String: Any])
        XCTAssertEqual(Set(jsonObject.keys), Set(expectedKeys))
    }

    func testSparseNilVsEmptyEncoding() throws {
        // nil fields must be omitted (inherit); explicit [] and "" must be encoded (clear).
        let sparse = PresetOverrides(
            model: nil,
            thinking: nil,
            tools: [],
            skills: nil,
            imageModel: ""
        )
        let encoded = try JSONEncoder().encode(sparse)
        let dict = try XCTUnwrap(JSONSerialization.jsonObject(with: encoded) as? [String: Any])

        XCTAssertNil(dict["model"])
        XCTAssertNil(dict["thinking"])
        XCTAssertNil(dict["skills"])
        XCTAssertEqual(dict["tools"] as? [String], [])
        XCTAssertEqual(dict["image_model"] as? String, "")

        let decoded = try JSONDecoder().decode(PresetOverrides.self, from: encoded)
        XCTAssertEqual(decoded, sparse)
    }

    func testRunOverridesSparseEncodingAndChatMode() throws {
        let runOverrides = RunOverrides(
            presetID: "agent_1",
            model: "model-a",
            thinking: "auto",
            tools: [],
            skills: nil,
            imageModel: ""
        )
        let data = try JSONEncoder().encode(runOverrides)
        let dict = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])

        XCTAssertEqual(dict["preset_id"] as? String, "agent_1")
        XCTAssertEqual(dict["model"] as? String, "model-a")
        XCTAssertEqual(dict["thinking"] as? String, "auto")
        XCTAssertEqual(dict["tools"] as? [String], [])
        XCTAssertNil(dict["skills"])
        XCTAssertEqual(dict["image_model"] as? String, "")
        XCTAssertNil(dict["chat"])

        let chatOverrides = RunOverrides(presetID: "builtin:chat", model: "model-a", thinking: "low", chat: true)
        let chatData = try JSONEncoder().encode(chatOverrides)
        let chatDict = try XCTUnwrap(JSONSerialization.jsonObject(with: chatData) as? [String: Any])
        XCTAssertEqual(chatDict["chat"] as? Bool, true)
        XCTAssertEqual(chatDict["preset_id"] as? String, "builtin:chat")
    }

    func testRememberedSelectionCodableRoundTrip() throws {
        let original = RememberedSelection(
            mode: .agent,
            agentId: "preset_1",
            modelId: "mdl_1",
            modelName: "Model A",
            lastAgentModelId: "mdl_1",
            temporary: PresetOverrides(thinking: "medium"),
            overrides: ["preset_1": PresetOverrides(tools: [], imageModel: "")]
        )
        let data = try JSONEncoder().encode(original)
        let decoded = try JSONDecoder().decode(RememberedSelection.self, from: data)
        XCTAssertEqual(decoded, original)
    }

    func testThinkingWithinFollowsCanonicalLadderRules() {
        let ladder = ["off", "low", "high"]
        XCTAssertEqual(ThinkingRules.thinkingWithin("auto", supported: ladder), "auto")
        XCTAssertEqual(ThinkingRules.thinkingWithin("high", supported: ladder), "high")
        // medium is equidistant between low and high; tie goes to stronger (high).
        XCTAssertEqual(ThinkingRules.thinkingWithin("medium", supported: ladder), "high")
        // minimal is closer to low than off, and non-off never lands on off.
        XCTAssertEqual(ThinkingRules.thinkingWithin("minimal", supported: ladder), "low")
        XCTAssertEqual(ThinkingRules.thinkingWithin("off", supported: ladder), "off")
        XCTAssertEqual(ThinkingRules.thinkingWithin("max", supported: ladder), "high")
    }
}
