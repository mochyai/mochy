import XCTest

final class MochyUITests: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = false
    }

    @MainActor
    func testServerConnectScreenAppearsWhenUnconfigured() throws {
        let app = XCUIApplication()
        app.launchEnvironment["MOCHY_UITEST_RESET"] = "1"
        app.launch()

        let urlField = app.textFields["serverConnect.urlField"]
        let probeButton = app.buttons["serverConnect.probeButton"]
        XCTAssertTrue(urlField.waitForExistence(timeout: 5))
        XCTAssertTrue(probeButton.exists)
        let windowFrame = app.windows.firstMatch.frame
        if !windowFrame.isEmpty {
            XCTAssertTrue(windowFrame.contains(urlField.frame), "URL field should remain inside window bounds")
            XCTAssertTrue(windowFrame.contains(probeButton.frame), "Probe button should remain inside window bounds")
        }
    }

    @MainActor
    func testAuthenticatedFlowChatResponderAndSettings() throws {
        let env = ProcessInfo.processInfo.environment
        guard let testServer = env["MOCHY_UITEST_SERVER"], !testServer.isEmpty,
              let testToken = env["MOCHY_UITEST_TOKEN"], !testToken.isEmpty else {
            throw XCTSkip("Set MOCHY_UITEST_SERVER and MOCHY_UITEST_TOKEN to run live simulator flow")
        }

        let app = XCUIApplication()
        app.launchEnvironment["MOCHY_UITEST_SERVER"] = testServer
        app.launchEnvironment["MOCHY_UITEST_TOKEN"] = testToken
        app.launch()

        // 1. Conversation List loads and opens New Chat (supports both Compact and Regular shells)
        let newChatButton = app.buttons["conversationList.newChatButton"]
        if !newChatButton.waitForExistence(timeout: 4) {
            let toggleSidebar = app.buttons["rail.toggleSidebar"]
            if toggleSidebar.exists {
                toggleSidebar.tap()
            }
        }
        XCTAssertTrue(newChatButton.waitForExistence(timeout: 10))
        newChatButton.tap()

        // 2. Open Responder popover and verify real controls, then dismiss cleanly
        let responderButton = app.buttons["composer.responderButton"]
        XCTAssertTrue(responderButton.waitForExistence(timeout: 5))
        responderButton.tap()

        let manageSettingsButton = app.buttons["responderMenu.openSettings"]
        XCTAssertTrue(manageSettingsButton.waitForExistence(timeout: 5))

        let firstModelRow = app.buttons.matching(
            NSPredicate(format: "identifier BEGINSWITH 'responderSheet.model.'")
        ).firstMatch
        let firstPresetRow = app.buttons.matching(
            NSPredicate(format: "identifier BEGINSWITH 'responderSheet.preset.'")
        ).firstMatch
        if firstModelRow.exists {
            firstModelRow.tap()
        } else if firstPresetRow.exists {
            firstPresetRow.tap()
        } else {
            app.textFields["composer.textField"].tap()
        }

        // 3. Send a message and handle AskUserQuestion if emitted by the test harness
        let textField = app.textFields["composer.textField"]
        XCTAssertTrue(textField.waitForExistence(timeout: 5))
        textField.tap()
        textField.typeText("Run smoke check")

        let sendButton = app.buttons["composer.sendButton"]
        XCTAssertTrue(sendButton.isEnabled)
        sendButton.tap()

        let askSubmit = app.buttons["askUser.submitButton"]
        if askSubmit.waitForExistence(timeout: 6) {
            let firstOption = app.buttons.matching(
                NSPredicate(format: "identifier BEGINSWITH 'askUser.option.'")
            ).firstMatch
            if firstOption.exists {
                firstOption.tap()
            }
            if askSubmit.isEnabled {
                askSubmit.tap()
            }
        }

        // 4. Switch to Settings (Regular nav capsule or Compact chat.backButton + tab bar)
        let regularSettingsTab = app.buttons["rail.tab.settings"]
        if regularSettingsTab.waitForExistence(timeout: 2) {
            regularSettingsTab.tap()
        } else if app.buttons["rail.toggleSidebar"].exists {
            app.buttons["rail.toggleSidebar"].tap()
            XCTAssertTrue(regularSettingsTab.waitForExistence(timeout: 4))
            regularSettingsTab.tap()
        } else {
            let chatBackButton = app.buttons["chat.backButton"]
            XCTAssertTrue(chatBackButton.waitForExistence(timeout: 5))
            chatBackButton.tap()

            let compactSettingsTab = app.tabBars.buttons["设置"]
            XCTAssertTrue(compactSettingsTab.waitForExistence(timeout: 5))
            compactSettingsTab.tap()
        }

        let displayRow = app.buttons["settings.row.display"]
        if !displayRow.waitForExistence(timeout: 3) {
            let toggleSidebar = app.buttons["rail.toggleSidebar"]
            if toggleSidebar.waitForExistence(timeout: 2) {
                toggleSidebar.tap()
            }
        }
        if displayRow.waitForExistence(timeout: 5) {
            displayRow.tap()
        }

        let pineSwatch = app.buttons["settings.accent.pine"]
        XCTAssertTrue(pineSwatch.waitForExistence(timeout: 5))
        pineSwatch.tap()

        let appearancePicker = app.otherElements["settings.appearancePicker"]
        let darkButton = appearancePicker.exists
            ? appearancePicker.buttons["深色"]
            : app.buttons["深色"]
        XCTAssertTrue(darkButton.waitForExistence(timeout: 5))
        darkButton.tap()
    }
}
