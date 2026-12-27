import Foundation

extension EnvironmentsStore {
    // MARK: - Environment Files

    public func loadFiles(
        environmentId: String,
        path: String = "/",
        limit: Int = 100,
        cursor: String? = nil,
        append: Bool = false
    ) async {
        filesGeneration &+= 1
        let gen = filesGeneration
        isFilesLoading = true
        filesError = nil
        defer {
            if gen == filesGeneration { isFilesLoading = false }
        }
        do {
            let resp = try await client.fetchFiles(
                environmentId: environmentId,
                path: path,
                limit: limit,
                cursor: cursor
            )
            guard gen == filesGeneration else { return }
            currentFilesPath = resp.currentPath
            parentFilesPath = resp.parentPath
            fileEntries = append ? (fileEntries + resp.entries) : resp.entries
            filesNextCursor = resp.nextCursor
            filesTruncated = resp.truncated
        } catch {
            if error is CancellationError { return }
            guard gen == filesGeneration else { return }
            filesError = error.localizedDescription
        }
    }

    @discardableResult
    public func uploadFile(
        environmentId: String,
        data: Data,
        filename: String,
        mimeType: String = "application/octet-stream"
    ) async throws -> UploadEnvironmentFileResponse {
        try await client.uploadFile(
            environmentId: environmentId,
            data: data,
            filename: filename,
            mimeType: mimeType
        )
    }

    // MARK: - Previews

    @discardableResult
    public func loadPreviews(environmentKey: String, isMachine: Bool = false) async -> [PreviewGrant] {
        let gen = (previewLoadGenerations[environmentKey] ?? 0) &+ 1
        previewLoadGenerations[environmentKey] = gen
        let epoch = previewMutationEpochs[environmentKey] ?? 0
        previewsLoading[environmentKey] = true
        previewErrors[environmentKey] = nil
        defer {
            if previewLoadGenerations[environmentKey] == gen {
                previewsLoading[environmentKey] = false
            }
        }
        do {
            let list = try await client.fetchPreviews(environmentId: environmentKey, isMachine: isMachine)
            guard previewLoadGenerations[environmentKey] == gen,
                  (previewMutationEpochs[environmentKey] ?? 0) == epoch else {
                return activePreviews(for: environmentKey)
            }
            previewsByEnv[environmentKey] = list
            return activePreviews(for: environmentKey)
        } catch {
            if error is CancellationError { return activePreviews(for: environmentKey) }
            if previewLoadGenerations[environmentKey] == gen,
               (previewMutationEpochs[environmentKey] ?? 0) == epoch {
                previewErrors[environmentKey] = error.localizedDescription
            }
            return []
        }
    }

    @discardableResult
    public func createPreview(
        environmentKey: String,
        request: CreatePreviewRequest
    ) async throws -> PreviewGrant {
        previewMutationEpochs[environmentKey] = (previewMutationEpochs[environmentKey] ?? 0) &+ 1
        previewErrors[environmentKey] = nil
        do {
            let grant = try await client.createPreview(environmentId: environmentKey, request: request)
            previewMutationEpochs[environmentKey] = (previewMutationEpochs[environmentKey] ?? 0) &+ 1
            let current = (previewsByEnv[environmentKey] ?? []).filter { $0.id != grant.id }
            previewsByEnv[environmentKey] = [grant] + current
            return grant
        } catch {
            previewErrors[environmentKey] = error.localizedDescription
            throw error
        }
    }

    public func mintOpenTicket(previewId: String, environmentKey: String? = nil) async throws -> OpenTicketResult {
        do {
            return try await client.mintPreviewOpenTicket(previewId: previewId)
        } catch let apiError as MochyAPIError where apiError.statusCode == 410 {
            if let key = environmentKey {
                previewMutationEpochs[key] = (previewMutationEpochs[key] ?? 0) &+ 1
            }
            revokedPreviewIds.insert(previewId)
            throw apiError
        }
    }

    public func revokePreview(previewId: String, environmentKey: String? = nil) async throws {
        if let key = environmentKey {
            previewMutationEpochs[key] = (previewMutationEpochs[key] ?? 0) &+ 1
        }
        do {
            try await client.revokePreview(previewId: previewId)
            revokedPreviewIds.insert(previewId)
        } catch let apiError as MochyAPIError where apiError.statusCode == 410 {
            revokedPreviewIds.insert(previewId)
        }
    }

    // MARK: - Machine Mutations

    @discardableResult
    public func renameMachine(id: String, name: String) async throws -> MachineInfo {
        let updated = try await client.renameMachine(id: id, name: name)
        if let idx = pairedMachines.firstIndex(where: { $0.id == id }) {
            pairedMachines[idx] = updated
        }
        if hostMachine?.id == id {
            hostMachine = updated
        }
        return updated
    }

    public func revokeMachine(id: String) async throws {
        try await client.revokeMachine(id: id)
        pairedMachines.removeAll(where: { $0.id == id })
        if defaultMachineId == id {
            defaultMachineId = ""
        }
    }

    public func setDefaultMachine(machineId: String) async throws {
        defaultMachineId = try await client.setDefaultEnvironment(machineId: machineId)
    }

    // MARK: - Device Pairing

    public func fetchInstallDownloadURL() async throws -> String {
        try await client.fetchInstallDownloadURL()
    }

    public func fetchPairPreview(token: String) async throws -> PairPreview {
        try await client.fetchPairPreview(token: token)
    }

    public func fetchPairPreview(code: String) async throws -> PairPreview {
        try await client.fetchPairPreview(code: code)
    }

    @discardableResult
    public func confirmPair(token: String, name: String) async throws -> PairConfirmResponse {
        let response = try await client.confirmPair(token: token, name: name)
        await loadAll()
        return response
    }

    @discardableResult
    public func confirmPair(code: String, name: String) async throws -> PairConfirmResponse {
        let response = try await client.confirmPair(code: code, name: name)
        await loadAll()
        return response
    }
}
