import MochyCore
import SwiftUI
import UIKit
import UniformTypeIdentifiers

extension EnvironmentFilesTabView {
    func downloadEntry(_ entry: ContainerFileEntry) {
        uploadError = ""
        let previewFile = PreviewFile(containerEntry: entry, containerId: targetId)
        Task {
            do {
                let url = try await filePreviewStore.exportTemporaryFile(for: previewFile)
                shareFileURL = IdentifiableURL(url: url)
            } catch {
                uploadError = error.localizedDescription
            }
        }
    }

    func handleFileImport(_ result: Result<[URL], Error>) {
        switch result {
        case .failure(let error):
            uploadError = error.localizedDescription
        case .success(let urls):
            guard let url = urls.first else { return }
            let uploadEnvId = env.id
            let uploadTargetId = targetId
            let uploadedEnv = env
            let currentDir = store.currentFilesPath.isEmpty ? rootDir : store.currentFilesPath
            let filename = url.lastPathComponent
            let mimeType = UTType(filenameExtension: url.pathExtension)?.preferredMIMEType
                ?? "application/octet-stream"

            uploadingName = filename
            uploadingEnvId = uploadEnvId
            uploadError = ""
            Task {
                let didStart = url.startAccessingSecurityScopedResource()
                defer {
                    if didStart { url.stopAccessingSecurityScopedResource() }
                    if uploadingEnvId == uploadEnvId {
                        uploadingName = ""
                        uploadingEnvId = nil
                    }
                }
                do {
                    let data = try Data(contentsOf: url)
                    try await store.uploadFile(
                        environmentId: uploadTargetId,
                        data: data,
                        filename: filename,
                        mimeType: mimeType
                    )
                    if isEnvironmentStillActive(
                        uploadedEnv: uploadedEnv,
                        uploadEnvId: uploadEnvId,
                        uploadTargetId: uploadTargetId
                    ) {
                        tactile.runEnded(succeeded: true)
                        await store.loadFiles(environmentId: uploadTargetId, path: currentDir)
                    }
                } catch {
                    if isEnvironmentStillActive(
                        uploadedEnv: uploadedEnv,
                        uploadEnvId: uploadEnvId,
                        uploadTargetId: uploadTargetId
                    ) {
                        uploadError = error.localizedDescription
                        tactile.runEnded(succeeded: false)
                    }
                }
            }
        }
    }

    func isEnvironmentStillActive(
        uploadedEnv: ContainerDetail,
        uploadEnvId: String,
        uploadTargetId: String
    ) -> Bool {
        let selected = router.selectedEnvironmentId
        guard !selected.isEmpty, loadedTargetId == uploadTargetId else { return false }
        return selected == uploadTargetId
            || selected == uploadEnvId
            || EnvironmentDisplay.isEnvMatch(uploadedEnv, id: selected)
    }

    func copyPath(_ value: String) {
        UIPasteboard.general.string = value
        tactile.branchSwitchTick()
        pathCopied = true
        copyResetTask?.cancel()
        copyResetTask = Task {
            do { try await Task.sleep(nanoseconds: 1_800_000_000) } catch { return }
            pathCopied = false
        }
    }
}
