import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class SettingsParityHardeningTests: XCTestCase {
    @MainActor
    func testWebSearchSubmitTokensPreventStaleClearAfterScopeReset() {
        let drafts = SettingsEditorDraftStore()
        let token1 = drafts.beginSubmitting(for: .webSearch)
        XCTAssertTrue(drafts.isSubmitting(for: .webSearch))

        drafts.clearAll()
        XCTAssertFalse(drafts.isSubmitting(for: .webSearch))

        let token2 = drafts.beginSubmitting(for: .webSearch)
        XCTAssertTrue(drafts.isSubmitting(for: .webSearch))

        // Stale defer from the cancelled submission must not unlock the newer submission.
        drafts.endSubmitting(token1, for: .webSearch)
        XCTAssertTrue(drafts.isSubmitting(for: .webSearch))

        drafts.endSubmitting(token2, for: .webSearch)
        XCTAssertFalse(drafts.isSubmitting(for: .webSearch))
    }

    @MainActor
    func testChannelNewReprobeFailurePreservesHasCompletedProbeAndBumpsSlotRevision() throws {
        let drafts = SettingsEditorDraftStore()
        let route = SettingsRoute.channelNew(presetId: "reprobe-guard")
        let wiz = UUID()
        let imported = [CatalogModel(id: "gpt-5", catalogId: "mdl_uuid_5", version: 3, name: "GPT-5")]
        let initial = SettingsChannelNewDraft(
            wizardSessionId: wiz,
            probeGeneration: 1,
            baseUrl: "https://api.example.test",
            selectedFormats: ["responses"],
            didSeedPreset: true
        )
        let rev0 = drafts.setDraft(.channelNew(initial), for: route, isDirty: true)

        let okProbe = ChannelProbeResult(auth: "ok", models: [
            ChannelProbedModel(id: "up-1", match: "gpt-5"),
            ChannelProbedModel(id: "up-2"),
        ])
        XCTAssertTrue(drafts.recordProbeOutcome(
            result: okProbe,
            error: nil,
            signature: initial.computedProbeSignature,
            for: route,
            wizardSessionId: wiz,
            probeGeneration: 1,
            importedModels: imported
        ))
        let rev1 = drafts.revision(for: route)
        XCTAssertEqual(rev1, rev0 + 1)
        var afterFirst = try XCTUnwrap(drafts.channelNewDraft(for: route))
        XCTAssertEqual(afterFirst.selectedUpstreamIDs, ["up-1"])
        XCTAssertTrue(afterFirst.hasCompletedProbe)

        // User deselects all models, then re-probes same connection and hits invalid auth.
        afterFirst.selectedUpstreamIDs = []
        let revManual = drafts.setDraft(.channelNew(afterFirst), for: route, isDirty: true)
        let invalidProbe = ChannelProbeResult(auth: "invalid", models: [ChannelProbedModel(id: "up-1", match: "gpt-5")])
        XCTAssertTrue(drafts.recordProbeOutcome(
            result: invalidProbe,
            error: nil,
            signature: nil,
            for: route,
            wizardSessionId: wiz,
            probeGeneration: 1,
            importedModels: imported
        ))
        XCTAssertEqual(drafts.revision(for: route), revManual + 1)
        let afterInvalid = try XCTUnwrap(drafts.channelNewDraft(for: route))
        XCTAssertNil(afterInvalid.probeResult)
        XCTAssertNotNil(afterInvalid.probeError)
        XCTAssertEqual(afterInvalid.selectedUpstreamIDs, [])
        XCTAssertTrue(afterInvalid.hasCompletedProbe)

        // Subsequent successful re-probe on the same connection must NOT re-auto-select models.
        XCTAssertTrue(drafts.recordProbeOutcome(
            result: okProbe,
            error: nil,
            signature: afterInvalid.computedProbeSignature,
            for: route,
            wizardSessionId: wiz,
            probeGeneration: 1,
            importedModels: imported
        ))
        let afterRecovery = try XCTUnwrap(drafts.channelNewDraft(for: route))
        XCTAssertEqual(afterRecovery.selectedUpstreamIDs, [])
        XCTAssertTrue(afterRecovery.hasCompletedProbe)

        // Stale probe generation is rejected without mutating draft or bumping revision.
        let revBeforeStale = drafts.revision(for: route)
        XCTAssertFalse(drafts.recordProbeOutcome(
            result: okProbe,
            error: nil,
            signature: afterRecovery.computedProbeSignature,
            for: route,
            wizardSessionId: wiz,
            probeGeneration: 99,
            importedModels: imported
        ))
        XCTAssertEqual(drafts.revision(for: route), revBeforeStale)

        // Changing connection params resets hasCompletedProbe, clears stale probe state, and re-enables auto-select.
        var edited = afterInvalid
        edited.baseUrl = "https://other.example.test"
        var isProbing = true
        XCTAssertTrue(edited.applyConnectionEdit(from: afterInvalid, isProbing: &isProbing))
        XCTAssertFalse(edited.hasCompletedProbe)
        XCTAssertNil(edited.probeError)
        XCTAssertNil(edited.probeResult)
        XCTAssertFalse(isProbing)
        _ = drafts.setDraft(.channelNew(edited), for: route, isDirty: true)
        XCTAssertTrue(drafts.recordProbeOutcome(
            result: okProbe,
            error: nil,
            signature: edited.computedProbeSignature,
            for: route,
            wizardSessionId: wiz,
            probeGeneration: edited.probeGeneration,
            importedModels: imported
        ))
        XCTAssertEqual(drafts.channelNewDraft(for: route)?.selectedUpstreamIDs, ["up-1"])
    }

    @MainActor
    func testResolveUnbindTargetRequiresCatalogResolutionForLinkedBindings() {
        let catalog = [
            CatalogModel(id: "gpt-5", catalogId: "mdl_uuid_5", version: 7, name: "GPT-5"),
        ]

        // Unlinked binding resolves cleanly with empty catalogId and nil modelVersion.
        let unlinked = SettingsAdminStore.resolveUnbindTarget(rawModelId: "", in: catalog)
        XCTAssertEqual(unlinked?.catalogId, "")
        XCTAssertNil(unlinked?.modelVersion)

        // Linked binding resolves by modelKey or catalogId to real catalog UUID + version.
        let byKey = SettingsAdminStore.resolveUnbindTarget(rawModelId: "gpt-5", in: catalog)
        XCTAssertEqual(byKey?.catalogId, "mdl_uuid_5")
        XCTAssertEqual(byKey?.modelVersion, 7)

        let byCatalogId = SettingsAdminStore.resolveUnbindTarget(rawModelId: "mdl_uuid_5", in: catalog)
        XCTAssertEqual(byCatalogId?.catalogId, "mdl_uuid_5")
        XCTAssertEqual(byCatalogId?.modelVersion, 7)

        // Missing catalog entry returns nil instead of falling back to business key + version 1.
        XCTAssertNil(SettingsAdminStore.resolveUnbindTarget(rawModelId: "gpt-5", in: []))
        XCTAssertNil(SettingsAdminStore.resolveUnbindTarget(rawModelId: "unknown-model", in: catalog))
    }

    @MainActor
    func testSettingsAdminScopeTokenDetectsResetAndAccountSwitch() async throws {
        let hostA = "scope-a-\(UUID().uuidString.prefix(8).lowercased()).test"
        let hostB = "scope-b-\(UUID().uuidString.prefix(8).lowercased()).test"
        for (host, sub) in [(hostA, "userA"), (hostB, "userB")] {
            MockURLProtocol.register(host: host) { req in
                switch req.url?.path ?? "" {
                case "/api/capabilities": return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
                case "/api/auth/userinfo": return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"\#(sub)","name":"\#(sub)","is_admin":true}"#.utf8))
                case "/api/auth/logout": return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
                default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
                }
            }
        }
        defer { MockURLProtocol.unregister(host: hostA); MockURLProtocol.unregister(host: hostB) }

        let defaults = UserDefaults(suiteName: "mochy.scope.tok.\(UUID().uuidString)")!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "scopetok"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(hostA)")!, token: "tokA")

        let admin = SettingsAdminStore(session: session)
        let tokenA = admin.captureScopeToken()
        XCTAssertTrue(admin.isCurrentScopeToken(tokenA))

        admin.resetForScopeChange()
        XCTAssertFalse(admin.isCurrentScopeToken(tokenA))

        let tokenA2 = admin.captureScopeToken()
        XCTAssertTrue(admin.isCurrentScopeToken(tokenA2))

        try await session.signInWithToken(origin: URL(string: "https://\(hostB)")!, token: "tokB")
        XCTAssertFalse(admin.isCurrentScopeToken(tokenA2))
    }

    @MainActor
    func testCloudSpaceScopeResetClearsShowHidden() {
        let store = CloudSpaceStore(client: CloudSpaceClient(session: APISession()))
        store.showHidden = true
        store.navigateTo("Documents/Specs")
        store.presentUploadPicker(.files, targetDirectory: "Documents/Specs")

        store.resetForScopeChange()
        XCTAssertFalse(store.showHidden)
        XCTAssertEqual(store.currentPath, "")
        XCTAssertNil(store.activePickerIntent)
    }

    @MainActor
    func testChannelNewBackgroundProbeOutcomeIgnoredWhileSubmittingPreservesRevision() throws {
        let drafts = SettingsEditorDraftStore()
        let route = SettingsRoute.channelNew(presetId: nil)
        let wiz = UUID()
        let initial = SettingsChannelNewDraft(
            wizardSessionId: wiz,
            probeGeneration: 1,
            step: 2,
            name: "Custom",
            baseUrl: "https://api.example.test",
            selectedFormats: ["openai-chat"],
            didSeedPreset: true
        )
        var expectedRevision = drafts.setDraft(.channelNew(initial), for: route, isDirty: true)
        let submitToken = drafts.beginSubmitting(for: route)

        let probed = ChannelProbeResult(auth: "ok", models: [
            ChannelProbedModel(id: "up-1", match: "gpt-5"),
        ])
        // Settling auto-probe outcomes (success or error) while submitting must be ignored and
        // must never bump slot revision or mutate the draft.
        XCTAssertFalse(drafts.recordProbeOutcome(
            result: probed,
            error: nil,
            signature: initial.computedProbeSignature,
            for: route,
            wizardSessionId: wiz,
            probeGeneration: 1
        ))
        XCTAssertFalse(drafts.recordProbeOutcome(
            result: nil,
            error: "timeout",
            signature: nil,
            for: route,
            wizardSessionId: wiz,
            probeGeneration: 1
        ))
        XCTAssertEqual(drafts.revision(for: route), expectedRevision)
        let duringSubmit = try XCTUnwrap(drafts.channelNewDraft(for: route))
        XCTAssertNil(duringSubmit.probeResult)
        XCTAssertNil(duringSubmit.probeError)
        XCTAssertEqual(duringSubmit.selectedUpstreamIDs, [])

        let created = AdminChannel(
            id: "ch-custom", channelId: "ch_uuid_1", version: 1, name: "Custom",
            baseUrl: "https://api.example.test", supportedFormats: ["openai-chat"]
        )
        expectedRevision = drafts.recordCreatedChannel(
            created, for: route, expectedRevision: expectedRevision, wizardSessionId: wiz
        )
        drafts.endSubmitting(submitToken, for: route)
        XCTAssertTrue(drafts.clearDraftIfUnchanged(for: route, expectedRevision: expectedRevision))
        XCTAssertNil(drafts.channelNewDraft(for: route))
    }

    @MainActor
    func testEnsureModelsLoadedForBindingThrowsOnFailurePopulatesAndFencesScopeReset() async throws {
        let host = "catalog-guard-\(UUID().uuidString.prefix(8).lowercased()).test"
        struct MockState: Sendable {
            var modelsStatus: Int = 500
            var fetchCount: Int = 0
            var enteredSignal: AsyncStream<Void>.Continuation?
            var releaseSemaphore: DispatchSemaphore?
        }
        let state = Mutex(MockState())

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"admin","name":"Admin","is_admin":true}"#.utf8))
            case "/api/models":
                let (status, entered, sem) = state.withLock { s -> (Int, AsyncStream<Void>.Continuation?, DispatchSemaphore?) in
                    s.fetchCount += 1
                    return (s.modelsStatus, s.enteredSignal, s.releaseSemaphore)
                }
                entered?.yield()
                sem?.wait()
                if status != 200 {
                    return (makeHTTPResponse(url: req.url!, statusCode: status), Data(#"{"error":"db down"}"#.utf8))
                }
                return (
                    makeHTTPResponse(url: req.url!),
                    Data(#"[{"id":"mdl_uuid_5","key":"gpt-5","name":"GPT-5","version":4}]"#.utf8)
                )
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let defaults = UserDefaults(suiteName: "mochy.catalog.guard.\(UUID().uuidString)")!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "catalogguard"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok")
        let admin = SettingsAdminStore(session: session)

        // 1. Catalog fetch failure must throw and leave models empty (never silently route to /unlinked).
        do {
            try await admin.ensureModelsLoadedForBinding()
            XCTFail("Expected ensureModelsLoadedForBinding to throw when /api/models fails")
        } catch {
            XCTAssertFalse(error is CancellationError)
        }
        XCTAssertTrue(admin.models.isEmpty)

        // 2. Retry succeeds and populates catalog so binding resolves real catalogId + version.
        state.withLock { $0.modelsStatus = 200 }
        try await admin.ensureModelsLoadedForBinding()
        XCTAssertEqual(admin.models.count, 1)
        let resolved = SettingsAdminStore.resolveCatalogModelForBinding(
            suggestedMatch: "gpt-5", upstreamId: "gpt-5", in: admin.models
        )
        XCTAssertEqual(resolved?.catalogId, "mdl_uuid_5")
        XCTAssertEqual(resolved?.version, 4)
        XCTAssertEqual(state.withLock { $0.fetchCount }, 2)

        // 3. Already-loaded catalog short-circuits without hitting the network.
        try await admin.ensureModelsLoadedForBinding()
        XCTAssertEqual(state.withLock { $0.fetchCount }, 2)

        // 4. Scope reset mid-flight throws CancellationError and discards stale catalog response.
        admin.resetForScopeChange()
        let sem = DispatchSemaphore(value: 0)
        let (enteredStream, enteredCont) = AsyncStream<Void>.makeStream()
        state.withLock {
            $0.enteredSignal = enteredCont
            $0.releaseSemaphore = sem
        }
        let task = Task { @MainActor in
            try await admin.ensureModelsLoadedForBinding()
        }
        var iterator = enteredStream.makeAsyncIterator()
        _ = await iterator.next()
        admin.resetForScopeChange()
        sem.signal()
        enteredCont.finish()
        do {
            try await task.value
            XCTFail("Expected CancellationError after scope reset mid-flight")
        } catch is CancellationError {
            // Expected.
        }
        XCTAssertTrue(admin.models.isEmpty)
    }

    @MainActor
    func testChannelBindingMutationCompletionSurvivesRemountAndClearsOnRetryOrReset() {
        let drafts = SettingsEditorDraftStore()
        let key = SettingsChannelBindingKey(channelId: "ch_1", modelId: "gpt-5", upstreamId: "gpt-5")
        let initial = SettingsChannelBindingDraft(
            upstreamID: "gpt-5-turbo",
            targetModelID: "gpt-5",
            baseChannelVersion: 2,
            baseModelVersion: 4,
            didHydrate: true
        )
        let rev = drafts.setChannelBindingDraft(initial, for: key, isDirty: true)
        let token1 = drafts.beginSubmittingChannelBinding(for: key)
        XCTAssertTrue(drafts.isSubmittingChannelBinding(for: key))
        XCTAssertFalse(drafts.consumeBindingMutationCompleted(for: key))

        // Simulate save completion while view is unmounted during Compact<->Regular remount.
        XCTAssertTrue(drafts.clearChannelBindingDraftIfUnchanged(for: key, expectedRevision: rev))
        drafts.markBindingMutationCompleted(for: key)
        drafts.endSubmittingChannelBinding(token1, for: key)
        XCTAssertFalse(drafts.isSubmittingChannelBinding(for: key))

        // Remounted view consumes completion exactly once to auto-close.
        XCTAssertTrue(drafts.consumeBindingMutationCompleted(for: key))
        XCTAssertFalse(drafts.consumeBindingMutationCompleted(for: key))

        // Failed mutation (e.g. HTTP 409) ends submitting without marking completion, keeping sheet open.
        let token2 = drafts.beginSubmittingChannelBinding(for: key)
        drafts.endSubmittingChannelBinding(token2, for: key)
        XCTAssertFalse(drafts.consumeBindingMutationCompleted(for: key))

        // New submission, prune, and clearAll each wipe stale completion flags.
        drafts.markBindingMutationCompleted(for: key)
        let token3 = drafts.beginSubmittingChannelBinding(for: key)
        XCTAssertFalse(drafts.consumeBindingMutationCompleted(for: key))
        drafts.endSubmittingChannelBinding(token3, for: key)

        drafts.markBindingMutationCompleted(for: key)
        drafts.prune(keeping: [])
        XCTAssertFalse(drafts.consumeBindingMutationCompleted(for: key))

        drafts.markBindingMutationCompleted(for: key)
        drafts.clearAll()
        XCTAssertFalse(drafts.consumeBindingMutationCompleted(for: key))
    }

    @MainActor
    func testBindingConflict409RefreshesCatalogModelsAndInvalidatesOnRefreshFailure() async throws {
        let host = "conflict-409-\(UUID().uuidString.prefix(8).lowercased()).test"
        struct ServerState: Sendable {
            var modelVersion: Int = 2
            var channelVersion: Int = 3
            var failModelsFetch: Bool = false
            var bindAttempts: [Int] = []
        }
        let state = Mutex(ServerState())

        MockURLProtocol.register(host: host) { req in
            let path = req.url?.path ?? ""
            switch path {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"admin","name":"Admin","is_admin":true}"#.utf8))
            case "/api/models":
                let (ver, shouldFail) = state.withLock { ($0.modelVersion, $0.failModelsFetch) }
                if shouldFail {
                    return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"catalog unavailable"}"#.utf8))
                }
                return (
                    makeHTTPResponse(url: req.url!),
                    Data(#"[{"id":"mdl_uuid_5","key":"gpt-5","name":"GPT-5","version":\#(ver)}]"#.utf8)
                )
            case "/api/channels":
                let chVer = state.withLock { $0.channelVersion }
                return (
                    makeHTTPResponse(url: req.url!),
                    Data(#"[{"id":"ch-1","channel_id":"ch_uuid_1","name":"Test","base_url":"https://api.example.test","supported_formats":["openai-chat"],"version":\#(chVer),"bindings":[]}]"#.utf8)
                )
            case "/api/catalog/mdl_uuid_5/bind":
                let bodyData = req.httpBody ?? Data()
                let sentVer = (try? JSONSerialization.jsonObject(with: bodyData) as? [String: Any])?["version"] as? Int ?? -1
                let accepted: Bool = state.withLock { s in
                    s.bindAttempts.append(sentVer)
                    if sentVer == s.modelVersion {
                        s.modelVersion += 1
                        return true
                    }
                    return false
                }
                if !accepted {
                    return (
                        makeHTTPResponse(url: req.url!, statusCode: 409),
                        Data(#"{"code":"conflict","message":"version conflict"}"#.utf8)
                    )
                }
                let nextVer = state.withLock { $0.modelVersion }
                return (makeHTTPResponse(url: req.url!), Data(#"{"version":\#(nextVer)}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let defaults = UserDefaults(suiteName: "mochy.conflict.409.\(UUID().uuidString)")!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "conflict409"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok")
        let admin = SettingsAdminStore(session: session)

        // Seed stale local catalog (version 1) while server is already at version 2.
        admin.models = [CatalogModel(id: "gpt-5", catalogId: "mdl_uuid_5", version: 1, name: "GPT-5")]

        do {
            _ = try await admin.addChannelBinding(
                providerId: "ch_uuid_1",
                modelId: "mdl_uuid_5",
                overrideApiId: "gpt-5",
                target: BindingTarget(channelId: "ch_uuid_1", channelVersion: 1, catalogId: "mdl_uuid_5", modelVersion: 1)
            )
            XCTFail("Expected HTTP 409 conflict for stale model version 1")
        } catch let error as MochyAPIError {
            guard case .httpStatus(409, _, _) = error else {
                return XCTFail("Expected 409 httpStatus, got \(error)")
            }
        }

        // Store must have refreshed both catalog models (v2) and channels (v3) on 409.
        XCTAssertEqual(admin.models.first?.version, 2)
        XCTAssertEqual(admin.channels.first?.version, 3)

        // Immediate retry using refreshed catalog version 2 succeeds and advances to version 3.
        let bumped = try await admin.addChannelBinding(
            providerId: "ch_uuid_1",
            modelId: "mdl_uuid_5",
            overrideApiId: "gpt-5",
            target: BindingTarget(
                channelId: "ch_uuid_1",
                channelVersion: admin.channels.first?.version,
                catalogId: "mdl_uuid_5",
                modelVersion: admin.models.first?.version
            )
        )
        XCTAssertEqual(bumped, 3)
        XCTAssertEqual(admin.models.first?.version, 3)
        XCTAssertEqual(state.withLock { $0.bindAttempts }, [1, 2])

        // If 409 refresh of /api/models fails transiently, stale catalog is cleared so next retry must refetch.
        state.withLock {
            $0.modelVersion = 5
            $0.failModelsFetch = true
        }
        do {
            _ = try await admin.addChannelBinding(
                providerId: "ch_uuid_1",
                modelId: "mdl_uuid_5",
                overrideApiId: "gpt-5-mini",
                target: BindingTarget(channelId: "ch_uuid_1", channelVersion: 3, catalogId: "mdl_uuid_5", modelVersion: 3)
            )
            XCTFail("Expected HTTP 409 conflict for stale model version 3")
        } catch let error as MochyAPIError {
            guard case .httpStatus(409, _, _) = error else {
                return XCTFail("Expected 409 httpStatus, got \(error)")
            }
        }
        XCTAssertTrue(admin.models.isEmpty)
    }
}
