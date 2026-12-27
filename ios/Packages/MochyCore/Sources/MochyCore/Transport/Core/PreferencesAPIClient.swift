import Foundation

/// REST client for server-synced preferences matching `web/src/shared/api/preferencesApi.ts`.
/// Failures propagate explicitly so callers never fabricate unconfirmed consent or defaults.
@MainActor
public struct PreferencesAPIClient {
    private static let memorySettingsPath = "/api/memory/settings"
    private static let experienceConsentPath = "/api/experience/consent"
    private static let modelSettingsPath = "/api/model/settings"

    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    // MARK: - Domain Endpoints

    public func getMemorySettings() async throws -> ServerPreferencesPatch {
        let req = try session.authorizedRequest(path: Self.memorySettingsPath, method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try Self.decodeMemoryResponse(data)
    }

    public func updateMemorySettings(
        enabled: Bool? = nil,
        model: String? = nil
    ) async throws -> ServerPreferencesPatch {
        var payload: [String: Any] = [:]
        if let enabled { payload["enabled"] = enabled }
        if let model { payload["model"] = model }
        guard !payload.isEmpty else {
            throw MochyAPIError.invalidRequest("No memory preference field set")
        }
        let body = try JSONSerialization.data(withJSONObject: payload)
        let req = try session.authorizedRequest(path: Self.memorySettingsPath, method: "PUT", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try Self.decodeMemoryResponse(data)
    }

    public func getExperienceConsent() async throws -> Bool {
        let req = try session.authorizedRequest(path: Self.experienceConsentPath, method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try Self.decodeConsentResponse(data)
    }

    public func updateExperienceConsent(enabled: Bool) async throws -> Bool {
        let body = try JSONSerialization.data(withJSONObject: ["enabled": enabled])
        let req = try session.authorizedRequest(path: Self.experienceConsentPath, method: "PUT", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try Self.decodeConsentResponse(data)
    }

    public func getModelSettings() async throws -> ServerPreferencesPatch {
        let req = try session.authorizedRequest(path: Self.modelSettingsPath, method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try Self.decodeModelResponse(data)
    }

    public func updateModelSettings(
        manualChannelSwitch: Bool? = nil,
        defaultImageModel: String? = nil,
        titleSummaryEnabled: Bool? = nil,
        titleSummaryModel: String? = nil
    ) async throws -> ServerPreferencesPatch {
        var payload: [String: Any] = [:]
        if let manualChannelSwitch { payload["manual_channel_switch"] = manualChannelSwitch }
        if let defaultImageModel { payload["default_image_model"] = defaultImageModel }
        if let titleSummaryEnabled { payload["title_summary_enabled"] = titleSummaryEnabled }
        if let titleSummaryModel { payload["title_summary_model"] = titleSummaryModel }
        guard !payload.isEmpty else {
            throw MochyAPIError.invalidRequest("No model preference field set")
        }
        let body = try JSONSerialization.data(withJSONObject: payload)
        let req = try session.authorizedRequest(path: Self.modelSettingsPath, method: "PUT", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try Self.decodeModelResponse(data)
    }

    // MARK: - Aggregated Reads & Writes

    /// Reads one domain or all three in parallel. For `.all`, partial failures return only the
    /// fulfilled domains so callers never fabricate unconfirmed values; total failure throws.
    public func getPreferences(topic: PreferenceTopic = .all) async throws -> ServerPreferencesPatch {
        switch topic {
        case .memory:
            return try await getMemorySettings()
        case .capture:
            let enabled = try await getExperienceConsent()
            return ServerPreferencesPatch(experienceImprovementEnabled: enabled)
        case .model:
            return try await getModelSettings()
        case .all:
            async let memoryRes = captureResult { try await self.getMemorySettings() }
            async let captureRes = captureResult { try await self.getExperienceConsent() }
            async let modelRes = captureResult { try await self.getModelSettings() }
            let (m, c, mod) = await (memoryRes, captureRes, modelRes)

            var confirmed = ServerPreferencesPatch()
            var firstError: Error?
            switch m {
            case .success(let patch): confirmed.merge(patch)
            case .failure(let err): firstError = firstError ?? err
            }
            switch c {
            case .success(let enabled): confirmed.experienceImprovementEnabled = enabled
            case .failure(let err): firstError = firstError ?? err
            }
            switch mod {
            case .success(let patch): confirmed.merge(patch)
            case .failure(let err): firstError = firstError ?? err
            }
            if confirmed.isEmpty {
                throw firstError ?? MochyAPIError.transport("Failed to load preferences")
            }
            return confirmed
        }
    }

    public func updatePreferences(_ patch: ServerPreferencesPatch) async throws -> ServerPreferencesPatch {
        let hasMemory = patch.memoryEnabled != nil || patch.memoryModel != nil
        let hasCapture = patch.experienceImprovementEnabled != nil
        let hasModel = patch.manualChannelSwitch != nil
            || patch.defaultImageModel != nil
            || patch.titleSummaryEnabled != nil
            || patch.titleSummaryModel != nil
        guard hasMemory || hasCapture || hasModel else {
            throw MochyAPIError.invalidRequest("No preference field set")
        }

        var combined = ServerPreferencesPatch()
        if hasMemory {
            let updated = try await updateMemorySettings(enabled: patch.memoryEnabled, model: patch.memoryModel)
            combined.merge(updated)
        }
        if let enabled = patch.experienceImprovementEnabled {
            combined.experienceImprovementEnabled = try await updateExperienceConsent(enabled: enabled)
        }
        if hasModel {
            let updated = try await updateModelSettings(
                manualChannelSwitch: patch.manualChannelSwitch,
                defaultImageModel: patch.defaultImageModel,
                titleSummaryEnabled: patch.titleSummaryEnabled,
                titleSummaryModel: patch.titleSummaryModel
            )
            combined.merge(updated)
        }
        return combined
    }

    // MARK: - Strict Response Decoders

    private func captureResult<T>(_ work: () async throws -> T) async -> Result<T, Error> {
        do {
            return .success(try await work())
        } catch {
            return .failure(error)
        }
    }

    private static func decodeJSONObject(_ data: Data) throws -> [String: Any] {
        do {
            guard let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                throw MochyAPIError.decodingFailed("Expected JSON object in preference response")
            }
            return obj
        } catch let error as MochyAPIError {
            throw error
        } catch {
            throw MochyAPIError.decodingFailed("Expected JSON object in preference response")
        }
    }

    private static func requireBool(_ obj: [String: Any], key: String) throws -> Bool {
        guard let raw = obj[key], let number = raw as? NSNumber, CFGetTypeID(number) == CFBooleanGetTypeID() else {
            throw MochyAPIError.decodingFailed("Invalid preference response: \(key) must be a boolean")
        }
        return number.boolValue
    }

    private static func optionalBool(_ obj: [String: Any], key: String) -> Bool? {
        guard let raw = obj[key], let number = raw as? NSNumber, CFGetTypeID(number) == CFBooleanGetTypeID() else {
            return nil
        }
        return number.boolValue
    }

    private static func decodeMemoryResponse(_ data: Data) throws -> ServerPreferencesPatch {
        let obj = try decodeJSONObject(data)
        let enabled = try requireBool(obj, key: "enabled")
        let retryAt = obj["retry_at"] as? String ?? ""
        return ServerPreferencesPatch(
            memoryEnabled: enabled,
            memoryModel: obj["model"] as? String,
            memoryDefaultModel: obj["default_model"] as? String,
            memoryRetryAt: retryAt
        )
    }

    private static func decodeConsentResponse(_ data: Data) throws -> Bool {
        let obj = try decodeJSONObject(data)
        return try requireBool(obj, key: "enabled")
    }

    private static func decodeModelResponse(_ data: Data) throws -> ServerPreferencesPatch {
        let obj = try decodeJSONObject(data)
        let manualSwitch = try requireBool(obj, key: "manual_channel_switch")
        return ServerPreferencesPatch(
            manualChannelSwitch: manualSwitch,
            defaultImageModel: obj["default_image_model"] as? String,
            titleSummaryEnabled: optionalBool(obj, key: "title_summary_enabled"),
            titleSummaryModel: obj["title_summary_model"] as? String
        )
    }
}
