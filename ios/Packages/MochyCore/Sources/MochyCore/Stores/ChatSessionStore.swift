import Foundation
import Observation
import Synchronization

@Observable
@MainActor
public final class ChatSessionStore {
    public static let draftKeyNew = "__new_draft__"
    public static let maxAttachments = 4
    static let detachedDraftKeyPrefix = "__inflight_new__:"

    struct InFlightQueuedSubmission {
        let draftKey: String
        let draftVersion: UInt64
        let text: String
        let clearComposerDraft: Bool
    }

    struct PendingAmbiguousAdmit: Equatable {
        let admitKey: String
        let draftVersion: UInt64
        let text: String
        let attachments: [MessageAttachment]
        var initialEnvironment: InitialBranchEnvironmentRequest? = nil
        var envPolicy: String? = nil
        var lockEnv: Bool? = nil
    }

    struct DraftSlot {
        var text: String = ""
        var version: UInt64 = 0
        var pendingUploads: [PendingUploadItem] = []
        var pendingFileUploads: [PendingFileUploadItem] = []
        var inFlightSubmissionCount: Int = 0
        var inFlightDraftVersions: Set<UInt64> = []
        var pendingAmbiguousAdmit: PendingAmbiguousAdmit?
        var isEphemeral: Bool = false

        var isEmpty: Bool {
            text.isEmpty && pendingUploads.isEmpty && pendingFileUploads.isEmpty
                && inFlightSubmissionCount == 0 && inFlightDraftVersions.isEmpty
                && pendingAmbiguousAdmit == nil
        }
    }

    public internal(set) var activeBranchId: String?
    public internal(set) var loadedBranchId: String?
    public internal(set) var reconciledBranchId: String?
    public internal(set) var activeTreeId: String?
    public private(set) var accountScopeEpoch: UInt64 = 0
    public private(set) var currentAccountKey: String?
    public private(set) var newDraftEpoch: UInt64 = 0
    public private(set) var recallingItemIds: Set<String> = []
    public private(set) var recallingBranchKeys: Set<String> = []
    public internal(set) var lastSendWasDefinitiveRejection: Bool = false
    public internal(set) var messages: [ChatMessageItem] = []
    public internal(set) var pendingQuestions: [PendingQuestionItem] = []
    public internal(set) var inboxItems: [InboxQueuedItem] = []
    public internal(set) var submittingForkBranchKeys: Set<String> = []
    public internal(set) var isLoadingHistory: Bool = false
    public internal(set) var isStreaming: Bool = false
    public internal(set) var isStopping: Bool = false
    public internal(set) var runStartedAt: Date?
    public internal(set) var latestTrouble: RunTroubleState?
    public internal(set) var liveEnvironmentFocus: StreamEnvironmentFocus?
    public internal(set) var liveEnvironmentFocusSeq: UInt64 = 0
    public internal(set) var errorMessage: String?

    /// Coordinator callbacks wired by the host app container (avoids store-to-store back-coupling).
    public var onBranchOpened: ((String) -> Void)?
    public var onDraftAdopted: ((String) -> Void)?
    public var onNewDraftDetachedForInFlight: ((String) -> Void)?
    public var onDraftSlotReleased: ((String) -> Void)?
    public var onDetachedDraftRestored: ((String, String?) -> Void)?
    public var canFitRestoredAttachments: ((_ attachments: [MessageAttachment], _ branchId: String?) -> Bool)?
    public var availableNewDraftAttachmentSlots: (() -> Int)?
    public var onRunEnded: ((String, RunOutcomeStatus) -> Void)?
    public var lookupBranchTitle: ((String) -> String?)?
    public var isBranchRunningInFeed: ((String) -> Bool)?
    public var lookupBranchTreeId: ((String) -> String?)?
    /// Optional host background grace-period hooks (e.g. `UIApplication.beginBackgroundTask`).
    /// Keeps `MochyCore` UIKit-free and macOS-compatible.
    public var beginBackgroundTask: (@MainActor (_ name: String) -> Int)?
    public var endBackgroundTask: (@MainActor (_ token: Int) -> Void)?

    public var draftText: String {
        get { draftSlotsByKey[currentDraftKey]?.text ?? "" }
        set { setDraft(newValue, forKey: currentDraftKey) }
    }

    public var pendingUploads: [PendingUploadItem] {
        draftSlotsByKey.keys.sorted().flatMap { draftSlotsByKey[$0]?.pendingUploads ?? [] }
    }

    public var pendingFileUploads: [PendingFileUploadItem] {
        draftSlotsByKey.keys.sorted().flatMap { draftSlotsByKey[$0]?.pendingFileUploads ?? [] }
    }

    public var inFlightSubmissionKeys: Set<String> {
        Set(draftSlotsByKey.compactMap { $0.value.inFlightSubmissionCount > 0 ? $0.key : nil })
    }

    let session: AppSessionStore
    let api: ChatAPIClient
    let treeClient: ConversationTreeClient
    let uploader: AttachmentUploader
    let sseClient: SSEClient
    let conversationCache: LastConversationCache
    let askUserDraftStore: AskUserDraftStore
    let userDefaults: UserDefaults
    let presenceClientID: String
    let presenceInterval: Duration

    var draftSlotsByKey: [String: DraftSlot] = [:]
    var detachedInFlightDraftKeysByEpoch: [UInt64: String] = [:]
    var cachedQueuedFileAttachmentsByItemId: [String: [MessageAttachment]] = [:]
    var cachedQueuedFileAttachmentsByAdmitKey: [String: [MessageAttachment]] = [:]
    var cachedQueuedFileBranchByAdmitKey: [String: String] = [:]
    var cachedQueuedFileMutationSeqByAdmitKey: [String: UInt64] = [:]
    var cachedQueuedFileMutationSeqByItemId: [String: UInt64] = [:]
    var queuedFileCacheMutationSeq: UInt64 = 0
    var inFlightBranchFileAdmitKeys: Set<String> = []
    var queuedAdmitKeyByItemId: [String: String] = [:]
    var inFlightQueuedSubmissions: [String: InFlightQueuedSubmission] = [:]
    var recalledAdmitKeys: Set<String> = []
    var deliveredInboxItemIds: Set<String> = []
    var inboxMutationSeq: UInt64 = 0
    var inboxItemAddedSeqById: [String: UInt64] = [:]
    private var recalledItemIds: Set<String> = []
    var visibleQuestionIds: Set<String> = []
    var streamTask: Task<Void, Never>?
    var streamGeneration: UInt64 = 0
    var activeRunId: String?
    var lastEventID: String?
    var lastStreamActivityAt: Date?
    var presenceTask: Task<Void, Never>?
    var presenceSeq: Int64 = 0
    var activeAdmitKey: String?
    var lastAppliedReducerEnvFocusSeq: UInt64 = 0
    var openGeneration: UInt64 = 0
    private var inFlightOpen: InFlightOpen?
    static let streamStaleThresholdSeconds: TimeInterval = 20

    private final class OpenWaiterGate: Sendable {
        let state: Mutex<(waiters: Set<UUID>, task: Task<Void, Never>?)>
        init(initialWaiter: UUID) { self.state = Mutex((waiters: [initialWaiter], task: nil)) }
        func setTask(_ task: Task<Void, Never>) {
            if state.withLock({ $0.task = task; return $0.waiters.isEmpty }) { task.cancel() }
        }
        func addWaiter(_ id: UUID) { state.withLock { _ = $0.waiters.insert(id) } } // Track coalesced caller for shared cancellation.
        func removeWaiter(_ id: UUID) {
            state.withLock { $0.waiters.remove(id); return $0.waiters.isEmpty ? $0.task : nil }?.cancel()
        }
    }

    private struct InFlightOpen {
        let accountKey: String?; let branchId: String; let generation: UInt64
        let gate: OpenWaiterGate; let task: Task<Void, Never>
    }

    public init(
        session: AppSessionStore,
        sseClient: SSEClient? = nil,
        conversationCache: LastConversationCache = LastConversationCache(),
        userDefaults: UserDefaults = .standard,
        presenceInterval: Duration = .seconds(10)
    ) {
        self.session = session
        self.api = ChatAPIClient(session: session.apiSession)
        self.treeClient = ConversationTreeClient(session: session.apiSession)
        self.uploader = AttachmentUploader(session: session.apiSession)
        self.sseClient = sseClient ?? SSEClient(session: session.apiSession)
        self.conversationCache = conversationCache
        self.askUserDraftStore = AskUserDraftStore(userDefaults: userDefaults)
        self.userDefaults = userDefaults
        self.presenceClientID = "ios-\(UUID().uuidString.prefix(12))"
        self.presenceInterval = presenceInterval
        self.currentAccountKey = deriveAuthenticatedAccountKey()
        if let accountKey = self.currentAccountKey {
            restoreDrafts(forAccountKey: accountKey)
            restoreQueuedFileAttachments(forAccountKey: accountKey)
        }
    }

    // MARK: - Computed Properties

    public var currentDraftKey: String {
        activeBranchId ?? Self.draftKeyNew
    }

    public var totalPendingAttachmentsCount: Int {
        pendingUploads.count + pendingFileUploads.count
    }

    /// Exact `runs.md` §3 logic: branch can be continued when idle and last visible message is not a complete text-only assistant reply.
    public var canContinue: Bool {
        guard !isStreaming, activeBranchId != nil else { return false }
        guard let tail = messages.last(where: { !$0.isHidden }) else { return false }
        return tail.role != .assistant || !tail.toolCalls.isEmpty || tail.isInterrupted
    }

    public var latestUsage: RoundUsage? {
        messages.last(where: { $0.role == .assistant && $0.usage != nil })?.usage
    }

    // MARK: - Open Branch / Draft & Scope Reset

    public func openBranch(_ branchId: String) async {
        guard !Task.isCancelled else { return }
        let accountKey = currentAccountKey
        let waiterId = UUID()

        // Coalesce overlapping openBranch calls for the exact same (accountKey, branchId)
        // so nav-sync callbacks do not cancel an in-flight history load mid-flight.
        if let existing = inFlightOpen,
           existing.accountKey == accountKey,
           existing.branchId == branchId,
           existing.generation == openGeneration,
           activeBranchId == branchId,
           !existing.task.isCancelled {
            existing.gate.addWaiter(waiterId)
            await withTaskCancellationHandler {
                await existing.task.value
            } onCancel: {
                existing.gate.removeWaiter(waiterId)
            }
            return
        }

        inFlightOpen?.task.cancel()
        inFlightOpen = nil

        openGeneration &+= 1
        let gen = openGeneration
        stopStream()
        stopPresenceLoop()
        clearStreamCursor()
        visibleQuestionIds.removeAll()

        activeBranchId = branchId
        if reconciledBranchId != branchId {
            loadedBranchId = nil
            reconciledBranchId = nil
        }
        activeTreeId = lookupBranchTreeId?(branchId)
        errorMessage = nil; latestTrouble = nil; liveEnvironmentFocus = nil; lastAppliedReducerEnvFocusSeq = 0
        isStopping = false
        pendingQuestions = []
        inboxItems = []
        inboxItemAddedSeqById = [:]

        if let accountKey,
           let cached = conversationCache.read(accountKey: accountKey, branchId: branchId, from: userDefaults) {
            messages = cached
        } else {
            messages = []
        }

        isLoadingHistory = true
        let gate = OpenWaiterGate(initialWaiter: waiterId)
        let loadTask = Task { @MainActor [weak self] in
            guard let self else { return }
            defer {
                if self.openGeneration == gen { self.isLoadingHistory = false }
                if self.inFlightOpen?.generation == gen { self.inFlightOpen = nil }
            }
            await self.reconcileBranch(branchId: branchId, expectedGen: gen)
            guard self.openGeneration == gen else { return }
            if self.isBranchRunningInFeed?(branchId) == true {
                self.startStream(branchId: branchId, fromRound: true, cursor: nil)
            }
        }
        inFlightOpen = InFlightOpen(accountKey: accountKey, branchId: branchId, generation: gen, gate: gate, task: loadTask)
        gate.setTask(loadTask)
        onBranchOpened?(branchId)

        await withTaskCancellationHandler {
            await loadTask.value
        } onCancel: {
            gate.removeWaiter(waiterId)
        }
    }

    public func openNewDraft() {
        inFlightOpen?.task.cancel()
        inFlightOpen = nil
        openGeneration &+= 1
        isLoadingHistory = false

        // If a new-draft submission is in flight, isolate its origin slot under an ephemeral key
        // so the fresh ⌘N draft starts clean and cannot collide on completion.
        if (draftSlotsByKey[Self.draftKeyNew]?.inFlightSubmissionCount ?? 0) > 0 {
            let departingEpoch = newDraftEpoch
            let ephemeralKey = "\(Self.detachedDraftKeyPrefix)\(departingEpoch)"
            detachedInFlightDraftKeysByEpoch[departingEpoch] = ephemeralKey
            var detached = draftSlotsByKey.removeValue(forKey: Self.draftKeyNew) ?? DraftSlot()
            detached.isEphemeral = true
            for idx in detached.pendingUploads.indices { detached.pendingUploads[idx].ownerKey = ephemeralKey }
            for idx in detached.pendingFileUploads.indices { detached.pendingFileUploads[idx].ownerKey = ephemeralKey }
            draftSlotsByKey[ephemeralKey] = detached
            draftSlotsByKey[Self.draftKeyNew] = DraftSlot(version: detached.version &+ 1)
            persistDrafts()
            onNewDraftDetachedForInFlight?(ephemeralKey)
        }

        newDraftEpoch &+= 1
        stopStream(); stopPresenceLoop(); clearStreamCursor()
        visibleQuestionIds.removeAll()
        activeBranchId = nil; loadedBranchId = nil; reconciledBranchId = nil; activeTreeId = nil
        messages = []; pendingQuestions = []; inboxItems = []; inboxItemAddedSeqById = [:]
        errorMessage = nil; latestTrouble = nil; liveEnvironmentFocus = nil; lastAppliedReducerEnvFocusSeq = 0; isStopping = false; runStartedAt = nil
    }

    public func switchBranch(to branchId: String) async {
        await openBranch(branchId)
    }

    /// Clears all in-memory chat state on logout, advances `accountScopeEpoch`, sets
    /// `currentAccountKey = nil`, and never restores persisted drafts.
    public func clearForLogout() {
        accountScopeEpoch &+= 1
        clearInMemoryState()
        currentAccountKey = nil
    }

    /// Transitions to an authenticated account scope, advancing `accountScopeEpoch`, clearing
    /// all prior in-memory state, and loading only `accountKey`'s persisted drafts.
    public func activateAccountScope(_ accountKey: String) {
        accountScopeEpoch &+= 1
        clearInMemoryState()
        currentAccountKey = accountKey
        restoreDrafts(forAccountKey: accountKey)
        restoreQueuedFileAttachments(forAccountKey: accountKey)
    }

    public func resetForScopeChange() {
        if let accountKey = deriveAuthenticatedAccountKey() {
            activateAccountScope(accountKey)
        } else {
            clearForLogout()
        }
    }

    private func clearInMemoryState() {
        inFlightOpen?.task.cancel(); inFlightOpen = nil
        openGeneration &+= 1; newDraftEpoch &+= 1
        stopStream(); stopPresenceLoop(); clearStreamCursor()
        visibleQuestionIds.removeAll()
        activeBranchId = nil; loadedBranchId = nil; reconciledBranchId = nil; activeTreeId = nil
        messages = []; pendingQuestions = []; inboxItems = []; inboxItemAddedSeqById = [:]
        recallingItemIds = []; recallingBranchKeys = []; recalledItemIds = []; recalledAdmitKeys = []
        deliveredInboxItemIds = []; inFlightQueuedSubmissions = [:]; inboxMutationSeq &+= 1
        submittingForkBranchKeys = []; lastSendWasDefinitiveRejection = false
        draftSlotsByKey = [:]; detachedInFlightDraftKeysByEpoch = [:]
        cachedQueuedFileAttachmentsByItemId = [:]; cachedQueuedFileAttachmentsByAdmitKey = [:]
        cachedQueuedFileBranchByAdmitKey = [:]; queuedAdmitKeyByItemId = [:]
        cachedQueuedFileMutationSeqByAdmitKey = [:]; cachedQueuedFileMutationSeqByItemId = [:]
        inFlightBranchFileAdmitKeys = []; queuedFileCacheMutationSeq &+= 1
        errorMessage = nil; latestTrouble = nil; liveEnvironmentFocus = nil; lastAppliedReducerEnvFocusSeq = 0
        isLoadingHistory = false; isStreaming = false; isStopping = false
        runStartedAt = nil; activeAdmitKey = nil
    }

    func isItemRecalled(_ itemId: String) -> Bool { recalledItemIds.contains(itemId) }
    func markItemRecalled(_ itemId: String) { recalledItemIds.insert(itemId) }
    func beginRecall(itemId: String, branchKey: String) -> Bool {
        guard !recallingItemIds.contains(itemId), !recallingBranchKeys.contains(branchKey) else { return false }
        recallingItemIds.insert(itemId)
        recallingBranchKeys.insert(branchKey)
        return true
    }
    func endRecall(itemId: String, branchKey: String) {
        recallingItemIds.remove(itemId)
        recallingBranchKeys.remove(branchKey)
    }
    func clearProvisionalOptimisticSend(clientID: String, admitKey: String) {
        messages.removeAll(where: { $0.id == clientID })
        if activeAdmitKey == admitKey { activeAdmitKey = nil }
        let hasActiveStream = streamTask.map { !$0.isCancelled } ?? false
        if !hasActiveStream {
            isStreaming = false; isStopping = false; runStartedAt = nil
        }
    }

    public func reset() { resetForScopeChange() }

    private func deriveAuthenticatedAccountKey() -> String? {
        guard case .ready(let server, let user, _) = session.state else { return nil }
        let sub = user.sub.isEmpty ? (server.lastUser?.sub ?? "anon") : user.sub
        return "\(server.id.uuidString):\(sub)"
    }
}
