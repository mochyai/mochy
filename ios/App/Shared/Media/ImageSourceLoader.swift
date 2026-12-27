import Foundation
import MochyCore
import Observation
import os
import Photos
import SwiftUI
import UIKit

/// Decoded image payload cached across ChatImages, ComposerImageTray, and ImageLightbox.
struct LoadedImageAsset: Equatable {
    let image: UIImage
    let data: Data
    let naturalSize: CGSize

    static func == (lhs: LoadedImageAsset, rhs: LoadedImageAsset) -> Bool {
        lhs.data.count == rhs.data.count && lhs.naturalSize == rhs.naturalSize
    }
}

/// Container-owned image loader implementing the exact Web fallback chain (`useImageSources.ts`):
/// local bytes / inline base64 -> direct URL -> batch signed-URL renewal -> authenticated proxy
/// `GET /api/branches/{id}/attachments/content?ref=...`.
///
/// Decoded `UIImage` and raw `Data` are retained ONLY in the bounded `NSCache` (80 items / 64 MiB),
/// never strongly held in an unbounded dictionary, and cleared on account/server scope changes.
@Observable
@MainActor
final class ImageSourceLoader {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ImageSourceLoader")

    enum EntryState: Equatable {
        case idle
        case loading
        case loaded(LoadedImageAsset)
        case failed
        case refreshing
    }

    private enum LoadPhase: Equatable {
        case loading
        case loaded
        case failed
        case refreshing
    }

    private weak var sessionStore: AppSessionStore?
    private weak var chatSessionStore: ChatSessionStore?

    private var phases: [String: LoadPhase] = [:]
    private var resolvedURLs: [String: String] = [:]
    private var cacheRevision: Int = 0
    private var inFlightTasks: [String: Task<Void, Never>] = [:]
    private let memoryCache = NSCache<NSString, CachedImageBox>()

    private final class CachedImageBox {
        let asset: LoadedImageAsset
        init(_ asset: LoadedImageAsset) { self.asset = asset }
    }

    init(sessionStore: AppSessionStore, chatSessionStore: ChatSessionStore) {
        self.sessionStore = sessionStore
        self.chatSessionStore = chatSessionStore
        memoryCache.countLimit = 80
        memoryCache.totalCostLimit = 64 * 1024 * 1024
    }

    func resetForScopeChange() {
        for task in inFlightTasks.values {
            task.cancel()
        }
        inFlightTasks.removeAll()
        phases.removeAll()
        resolvedURLs.removeAll()
        memoryCache.removeAllObjects()
        cacheRevision &+= 1
    }

    func state(for item: ChatMediaItem) -> EntryState {
        if item.deleted { return .failed }
        access(keyPath: \.cacheRevision)
        let key = item.cacheKey
        if let cached = memoryCache.object(forKey: key as NSString) {
            return .loaded(cached.asset)
        }
        switch phases[key] {
        case .loading: return .loading
        case .refreshing: return .refreshing
        case .failed: return .failed
        case .loaded, .none: return .idle
        }
    }

    func loadedAsset(for item: ChatMediaItem) -> LoadedImageAsset? {
        if case .loaded(let asset) = state(for: item) {
            return asset
        }
        return nil
    }

    func loadIfNeeded(item: ChatMediaItem, branchId: String? = nil) {
        guard !item.deleted else { return }
        let key = item.cacheKey
        if memoryCache.object(forKey: key as NSString) != nil {
            return
        }
        if let phase = phases[key], phase == .loading || phase == .refreshing {
            return
        }
        startFetch(item: item, branchId: branchId, forceRefresh: false)
    }

    func refresh(item: ChatMediaItem, branchId: String? = nil) {
        guard !item.deleted else { return }
        let key = item.cacheKey
        inFlightTasks[key]?.cancel()
        memoryCache.removeObject(forKey: key as NSString)
        startFetch(item: item, branchId: branchId, forceRefresh: true)
    }

    private func startFetch(item: ChatMediaItem, branchId: String?, forceRefresh: Bool) {
        let key = item.cacheKey
        phases[key] = forceRefresh ? .refreshing : .loading

        // 1. Immediate local bytes or inline base64
        if let localData = item.localData, let asset = Self.decodeAsset(from: localData) {
            store(asset: asset, forKey: key)
            return
        }
        if let b64 = item.inlineBase64,
           let raw = Data(base64Encoded: b64),
           let asset = Self.decodeAsset(from: raw) {
            store(asset: asset, forKey: key)
            return
        }

        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            defer { self.inFlightTasks.removeValue(forKey: key) }

            let activeBranch = branchId ?? self.chatSessionStore?.activeBranchId

            // 2. Direct signed URL (unless forcing refresh of an expired URL)
            if !forceRefresh,
               let urlStr = self.resolvedURLs[key] ?? item.url,
               let url = URL(string: urlStr),
               let asset = await self.fetchURL(url) {
                self.store(asset: asset, forKey: key)
                return
            }

            // 3. Renew signed URL via POST /api/branches/{id}/attachments/resolve
            let targetRef = item.ref ?? item.sourceRef ?? item.quotedRef
            if let targetRef, !targetRef.isEmpty,
               let chatStore = self.chatSessionStore {
                do {
                    let resolved = try await chatStore.resolveAttachments(refs: [targetRef], branchId: activeBranch)
                    if let entry = resolved[targetRef],
                       let freshURLStr = entry.url,
                       let freshURL = URL(string: freshURLStr) {
                        self.resolvedURLs[key] = freshURLStr
                        if let asset = await self.fetchURL(freshURL) {
                            self.store(asset: asset, forKey: key)
                            return
                        }
                    }
                } catch {
                    if Task.isCancelled { return }
                    Self.logger.debug("Attachment URL renewal failed: \(error.localizedDescription, privacy: .public)")
                }
            }

            // 4. Authenticated proxy fallback: GET /api/branches/{id}/attachments/content?ref=...
            if let targetRef, !targetRef.isEmpty,
               let chatStore = self.chatSessionStore {
                do {
                    let (proxyData, _) = try await chatStore.fetchAttachmentContent(ref: targetRef, branchId: activeBranch)
                    if let asset = Self.decodeAsset(from: proxyData) {
                        self.store(asset: asset, forKey: key)
                        return
                    }
                } catch {
                    if Task.isCancelled { return }
                    Self.logger.debug("Attachment proxy fetch failed: \(error.localizedDescription, privacy: .public)")
                }
            }

            // 5. Final retry on original URL if forceRefresh skipped step 2
            if forceRefresh,
               let urlStr = item.url,
               let url = URL(string: urlStr),
               let asset = await self.fetchURL(url) {
                self.store(asset: asset, forKey: key)
                return
            }

            guard !Task.isCancelled else { return }
            self.phases[key] = .failed
        }
        inFlightTasks[key] = task
    }

    private func fetchURL(_ url: URL) async -> LoadedImageAsset? {
        guard let sessionStore else { return nil }
        do {
            let (data, response) = try await sessionStore.fetchMediaData(
                from: url,
                requiresAuth: false,
                cachePolicy: .returnCacheDataElseLoad
            )
            if let http = response as? HTTPURLResponse, !(200...299).contains(http.statusCode) {
                return nil
            }
            return Self.decodeAsset(from: data)
        } catch {
            if !(error is CancellationError) {
                Self.logger.debug("Direct image fetch failed: \(error.localizedDescription, privacy: .public)")
            }
            return nil
        }
    }

    private func store(asset: LoadedImageAsset, forKey key: String) {
        memoryCache.setObject(CachedImageBox(asset), forKey: key as NSString, cost: asset.data.count)
        phases[key] = .loaded
        cacheRevision &+= 1
    }

    static func decodeAsset(from data: Data) -> LoadedImageAsset? {
        guard let image = UIImage(data: data) else { return nil }
        let pixelWidth = image.cgImage.map { CGFloat($0.width) } ?? (image.size.width * image.scale)
        let pixelHeight = image.cgImage.map { CGFloat($0.height) } ?? (image.size.height * image.scale)
        return LoadedImageAsset(
            image: image,
            data: data,
            naturalSize: CGSize(width: pixelWidth, height: pixelHeight)
        )
    }
}

// MARK: - Native Photo Library Saving & Share Sheet

enum PhotoSaveOutcome: Equatable, Sendable {
    case savedToPhotos
    case deniedPermission
    case failed
}

@MainActor
enum NativePhotoSaver {
    static func saveToPhotos(data: Data) async -> PhotoSaveOutcome {
        let status = await PHPhotoLibrary.requestAuthorization(for: .addOnly)
        guard status == .authorized || status == .limited else {
            return .deniedPermission
        }
        do {
            try await PHPhotoLibrary.shared().performChanges {
                let request = PHAssetCreationRequest.forAsset()
                request.addResource(with: .photo, data: data, options: nil)
            }
            return .savedToPhotos
        } catch {
            return .failed
        }
    }
}

// MARK: - Media Byte Formatter

enum MediaByteFormatter {
    static func format(_ bytes: Int64) -> String {
        let count = max(0, bytes)
        if count < 1024 { return "\(count) B" }
        let kb = Double(count) / 1024.0
        if kb < 1024 { return String(format: "%.1f KB", kb) }
        let mb = kb / 1024.0
        if mb < 1024 { return String(format: "%.1f MB", mb) }
        return String(format: "%.2f GB", mb / 1024.0)
    }
}
