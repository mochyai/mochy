import Foundation
import MochyCore
import UIKit
import UniformTypeIdentifiers

/// Memory-bounded attachment extractor for Share Extension inputs.
/// Enforces `ChatSessionStore.maxAttachments` and delegates image normalization to `ChatImageNormalizer`.
enum ShareAttachmentExtractor: Sendable {
    @MainActor
    static func extract(from extensionItems: [NSExtensionItem]) async -> ExtractedSharePayload {
        let maxAttachments = ChatSessionStore.maxAttachments
        var texts: [String] = []
        var urls: [String] = []
        var seenURLs = Set<String>()
        var images: [ExtractedShareImage] = []
        var files: [ExtractedShareFile] = []
        var warnings: [String] = []
        var didDropOverflow = false

        var imageIndex = 0
        var fileIndex = 0

        for item in extensionItems {
            let providers = item.attachments ?? []
            var itemTexts: [String] = []

            for provider in providers {
                let hasAttachmentSlot = (images.count + files.count) < maxAttachments
                let loaded = await extractProvider(
                    provider,
                    nextImageIndex: imageIndex + 1,
                    nextFileIndex: fileIndex + 1,
                    hasAttachmentSlot: hasAttachmentSlot
                )
                switch loaded {
                case .image(let image):
                    if images.count + files.count < maxAttachments {
                        imageIndex += 1
                        images.append(image)
                    } else {
                        didDropOverflow = true
                    }
                case .file(let file):
                    if images.count + files.count < maxAttachments {
                        fileIndex += 1
                        files.append(file)
                    } else {
                        didDropOverflow = true
                    }
                case .webURL(let urlString):
                    if seenURLs.insert(urlString).inserted {
                        urls.append(urlString)
                    }
                case .text(let text):
                    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !trimmed.isEmpty, !itemTexts.contains(trimmed) {
                        itemTexts.append(trimmed)
                    }
                case .warning(let message):
                    if !warnings.contains(message) {
                        warnings.append(message)
                    }
                case .overflow:
                    didDropOverflow = true
                case .empty:
                    break
                }
            }

            if let contentText = item.attributedContentText?.string
                .trimmingCharacters(in: .whitespacesAndNewlines),
                !contentText.isEmpty,
                !seenURLs.contains(contentText),
                !itemTexts.contains(contentText),
                !texts.contains(contentText)
            {
                texts.append(contentText)
            }

            for text in itemTexts where !seenURLs.contains(text) && !texts.contains(text) {
                texts.append(text)
            }
        }

        if didDropOverflow {
            let overflowMessage = "单次最多分享 \(maxAttachments) 个附件，超出的部分已忽略"
            if !warnings.contains(overflowMessage) {
                warnings.append(overflowMessage)
            }
        }

        return ExtractedSharePayload(
            texts: texts,
            urls: urls,
            images: images,
            files: files,
            warnings: warnings
        )
    }

    @MainActor
    private static func extractProvider(
        _ provider: NSItemProvider,
        nextImageIndex: Int,
        nextFileIndex: Int,
        hasAttachmentSlot: Bool
    ) async -> LoadedProviderItem {
        let suggestedName = provider.suggestedName

        if provider.hasItemConformingToTypeIdentifier(UTType.image.identifier) {
            guard hasAttachmentSlot else { return .overflow }
            return await loadImage(
                from: provider,
                suggestedName: suggestedName,
                index: nextImageIndex
            )
        }

        if provider.hasItemConformingToTypeIdentifier(UTType.pdf.identifier) {
            guard hasAttachmentSlot else { return .overflow }
            return await loadFileRepresentation(
                from: provider,
                typeIdentifier: UTType.pdf.identifier,
                suggestedName: suggestedName,
                fallbackExtension: "pdf",
                index: nextFileIndex
            )
        }

        if provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
            guard hasAttachmentSlot else { return .overflow }
            return await loadFileURLItem(
                from: provider,
                suggestedName: suggestedName,
                imageIndex: nextImageIndex,
                fileIndex: nextFileIndex
            )
        }

        if provider.hasItemConformingToTypeIdentifier(UTType.url.identifier) {
            return await loadURLItem(
                from: provider,
                suggestedName: suggestedName,
                imageIndex: nextImageIndex,
                fileIndex: nextFileIndex,
                hasAttachmentSlot: hasAttachmentSlot
            )
        }

        if provider.hasItemConformingToTypeIdentifier(UTType.plainText.identifier) {
            return await loadTextItem(from: provider, typeIdentifier: UTType.plainText.identifier)
        }

        if provider.hasItemConformingToTypeIdentifier(UTType.text.identifier) {
            return await loadTextItem(from: provider, typeIdentifier: UTType.text.identifier)
        }

        if provider.hasItemConformingToTypeIdentifier(UTType.data.identifier) {
            guard hasAttachmentSlot else { return .overflow }
            return await loadFileRepresentation(
                from: provider,
                typeIdentifier: UTType.data.identifier,
                suggestedName: suggestedName,
                fallbackExtension: "bin",
                index: nextFileIndex
            )
        }

        return .empty
    }

    @MainActor
    private static func loadImage(
        from provider: NSItemProvider,
        suggestedName: String?,
        index: Int
    ) async -> LoadedProviderItem {
        let fileResult: LoadedProviderItem = await withCheckedContinuation { continuation in
            let _ = provider.loadFileRepresentation(forTypeIdentifier: UTType.image.identifier) { url, _ in // Progress handle unused for one-shot extraction.
                guard let url else {
                    continuation.resume(returning: .empty)
                    return
                }
                let result = ShareAttachmentMediaProcessor.processImageFile(
                    at: url,
                    suggestedName: suggestedName,
                    index: index
                )
                continuation.resume(returning: result)
            }
        }
        if case .empty = fileResult {
            return await loadImageFallback(from: provider, suggestedName: suggestedName, index: index)
        }
        return fileResult
    }

    @MainActor
    private static func loadImageFallback(
        from provider: NSItemProvider,
        suggestedName: String?,
        index: Int
    ) async -> LoadedProviderItem {
        await withCheckedContinuation { continuation in
            provider.loadItem(forTypeIdentifier: UTType.image.identifier, options: nil) { item, error in
                if let error {
                    continuation.resume(returning: .warning("读取图片失败：\(error.localizedDescription)"))
                    return
                }
                if let url = item as? URL {
                    continuation.resume(
                        returning: ShareAttachmentMediaProcessor.processImageFile(
                            at: url,
                            suggestedName: suggestedName,
                            index: index
                        )
                    )
                    return
                }
                if let data = item as? Data {
                    continuation.resume(
                        returning: ShareAttachmentMediaProcessor.processImageData(
                            data,
                            baseFilename: suggestedName,
                            index: index
                        )
                    )
                    return
                }
                if let uiImage = item as? UIImage {
                    continuation.resume(
                        returning: ShareAttachmentMediaProcessor.processUIImage(
                            uiImage,
                            baseFilename: suggestedName,
                            index: index
                        )
                    )
                    return
                }
                continuation.resume(returning: .warning("无法解析所选图片"))
            }
        }
    }

    @MainActor
    private static func loadFileURLItem(
        from provider: NSItemProvider,
        suggestedName: String?,
        imageIndex: Int,
        fileIndex: Int
    ) async -> LoadedProviderItem {
        await withCheckedContinuation { continuation in
            provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, error in
                if let error {
                    continuation.resume(returning: .warning("读取文件失败：\(error.localizedDescription)"))
                    return
                }
                if let url = ShareAttachmentMediaProcessor.extractURL(from: item), url.isFileURL {
                    continuation.resume(
                        returning: ShareAttachmentMediaProcessor.readLocalFile(
                            at: url,
                            suggestedName: suggestedName,
                            fallbackExtension: nil,
                            imageIndex: imageIndex,
                            fileIndex: fileIndex
                        )
                    )
                    return
                }
                continuation.resume(returning: .empty)
            }
        }
    }

    @MainActor
    private static func loadURLItem(
        from provider: NSItemProvider,
        suggestedName: String?,
        imageIndex: Int,
        fileIndex: Int,
        hasAttachmentSlot: Bool
    ) async -> LoadedProviderItem {
        await withCheckedContinuation { continuation in
            provider.loadItem(forTypeIdentifier: UTType.url.identifier, options: nil) { item, error in
                if let error {
                    continuation.resume(returning: .warning("读取链接失败：\(error.localizedDescription)"))
                    return
                }
                guard let url = ShareAttachmentMediaProcessor.extractURL(from: item) else {
                    continuation.resume(returning: .empty)
                    return
                }
                if url.isFileURL {
                    guard hasAttachmentSlot else {
                        continuation.resume(returning: .overflow)
                        return
                    }
                    continuation.resume(
                        returning: ShareAttachmentMediaProcessor.readLocalFile(
                            at: url,
                            suggestedName: suggestedName,
                            fallbackExtension: nil,
                            imageIndex: imageIndex,
                            fileIndex: fileIndex
                        )
                    )
                    return
                }
                let trimmed = url.absoluteString.trimmingCharacters(in: .whitespacesAndNewlines)
                continuation.resume(returning: trimmed.isEmpty ? .empty : .webURL(trimmed))
            }
        }
    }

    @MainActor
    private static func loadTextItem(
        from provider: NSItemProvider,
        typeIdentifier: String
    ) async -> LoadedProviderItem {
        await withCheckedContinuation { continuation in
            provider.loadItem(forTypeIdentifier: typeIdentifier, options: nil) { item, error in
                if let error {
                    continuation.resume(returning: .warning("读取文本失败：\(error.localizedDescription)"))
                    return
                }
                if let text = item as? String {
                    continuation.resume(returning: .text(text))
                } else if let attributed = item as? NSAttributedString {
                    continuation.resume(returning: .text(attributed.string))
                } else if let data = item as? Data,
                          let text = String(data: data, encoding: .utf8)
                {
                    continuation.resume(returning: .text(text))
                } else if let url = item as? URL {
                    continuation.resume(returning: url.isFileURL ? .empty : .webURL(url.absoluteString))
                } else {
                    continuation.resume(returning: .empty)
                }
            }
        }
    }

    @MainActor
    private static func loadFileRepresentation(
        from provider: NSItemProvider,
        typeIdentifier: String,
        suggestedName: String?,
        fallbackExtension: String,
        index: Int
    ) async -> LoadedProviderItem {
        await withCheckedContinuation { continuation in
            let _ = provider.loadFileRepresentation(forTypeIdentifier: typeIdentifier) { url, error in // Progress handle unused for one-shot extraction.
                if let error {
                    continuation.resume(returning: .warning("读取文件失败：\(error.localizedDescription)"))
                    return
                }
                guard let url else {
                    continuation.resume(returning: .empty)
                    return
                }
                continuation.resume(
                    returning: ShareAttachmentMediaProcessor.readLocalFile(
                        at: url,
                        suggestedName: suggestedName,
                        fallbackExtension: fallbackExtension,
                        imageIndex: index,
                        fileIndex: index
                    )
                )
            }
        }
    }
}
