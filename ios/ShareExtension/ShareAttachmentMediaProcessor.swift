import CoreGraphics
import Foundation
import ImageIO
import MochyCore
import UIKit
import UniformTypeIdentifiers

struct ExtractedShareImage: Identifiable, Sendable {
    let id: UUID
    let filename: String
    let mimeType: String
    let data: Data
    let byteSize: Int
    let previewImage: UIImage?
}

struct ExtractedShareFile: Identifiable, Sendable {
    let id: UUID
    let filename: String
    let mimeType: String
    let data: Data
    let byteSize: Int
}

struct ExtractedSharePayload: Sendable {
    let texts: [String]
    let urls: [String]
    let images: [ExtractedShareImage]
    let files: [ExtractedShareFile]
    let warnings: [String]
}

enum LoadedProviderItem: Sendable {
    case image(ExtractedShareImage)
    case file(ExtractedShareFile)
    case webURL(String)
    case text(String)
    case warning(String)
    case overflow
    case empty
}

enum ShareAttachmentMediaProcessor: Sendable {
    static let maxFileBytes = 25 * 1024 * 1024
    static let maxExportImagePixelSize = 2048
    static let maxPreviewPixelSize = 240
    static let jpegCompressionQuality: CGFloat = 0.88

    static func readLocalFile(
        at url: URL,
        suggestedName: String?,
        fallbackExtension: String?,
        imageIndex: Int,
        fileIndex: Int
    ) -> LoadedProviderItem {
        let didAccess = url.startAccessingSecurityScopedResource()
        defer {
            if didAccess {
                url.stopAccessingSecurityScopedResource()
            }
        }

        let resolvedName = resolveFilename(
            suggestedName: suggestedName,
            url: url,
            fallbackStem: "file-\(fileIndex)",
            fallbackExtension: fallbackExtension
        )

        let resourceValues: URLResourceValues
        do {
            resourceValues = try url.resourceValues(forKeys: [.fileSizeKey, .contentTypeKey, .isDirectoryKey])
        } catch {
            return .warning("无法访问「\(resolvedName)」：\(error.localizedDescription)")
        }

        if resourceValues.isDirectory == true {
            return .warning("暂不支持直接分享文件夹「\(resolvedName)」")
        }

        if let contentType = resourceValues.contentType, contentType.conforms(to: .image) {
            return processImageFileUnlocked(
                at: url,
                suggestedName: resolvedName,
                contentType: contentType,
                index: imageIndex
            )
        }

        if let fileSize = resourceValues.fileSize, fileSize > maxFileBytes {
            return .warning("已跳过「\(resolvedName)」，单个文件不能超过 25 MB")
        }

        let data: Data
        do {
            data = try Data(contentsOf: url, options: [.mappedIfSafe])
        } catch {
            return .warning("读取「\(resolvedName)」失败：\(error.localizedDescription)")
        }

        if data.count > maxFileBytes {
            return .warning("已跳过「\(resolvedName)」，单个文件不能超过 25 MB")
        }

        guard !data.isEmpty else {
            return .warning("已跳过空文件「\(resolvedName)」")
        }

        let mimeType = resolveMIMEType(url: url, contentType: resourceValues.contentType)
        return .file(
            ExtractedShareFile(
                id: UUID(),
                filename: resolvedName,
                mimeType: mimeType,
                data: data,
                byteSize: data.count
            )
        )
    }

    static func processImageFile(
        at url: URL,
        suggestedName: String?,
        index: Int
    ) -> LoadedProviderItem {
        let didAccess = url.startAccessingSecurityScopedResource()
        defer {
            if didAccess {
                url.stopAccessingSecurityScopedResource()
            }
        }
        let contentType: UTType?
        do {
            contentType = try url.resourceValues(forKeys: [.contentTypeKey]).contentType
        } catch {
            contentType = nil
        }
        return processImageFileUnlocked(
            at: url,
            suggestedName: suggestedName,
            contentType: contentType,
            index: index
        )
    }

    static func processImageData(
        _ data: Data,
        baseFilename: String?,
        mimeType: String? = nil,
        utTypeIdentifier: String? = nil,
        index: Int
    ) -> LoadedProviderItem {
        guard !data.isEmpty else {
            return .warning(ChatImageError.emptyData.localizedDescription)
        }

        let detectedUTType: String?
        if let utTypeIdentifier, !utTypeIdentifier.isEmpty {
            detectedUTType = utTypeIdentifier
        } else if let source = CGImageSourceCreateWithData(data as CFData, nil) {
            detectedUTType = CGImageSourceGetType(source) as String?
        } else {
            detectedUTType = nil
        }

        let resolvedMIME = mimeType
            ?? detectedUTType.flatMap { UTType($0)?.preferredMIMEType }
        let resolvedName = resolveImageFilename(
            baseFilename: baseFilename,
            utTypeIdentifier: detectedUTType,
            index: index
        )

        let normalized: NormalizedChatImage
        do {
            normalized = try ChatImageNormalizer.normalize(
                data: data,
                filename: resolvedName,
                mimeType: resolvedMIME,
                utTypeIdentifier: detectedUTType,
                jpegQuality: jpegCompressionQuality,
                maxPixelDimension: maxExportImagePixelSize
            )
        } catch {
            return .warning(error.localizedDescription)
        }

        if normalized.data.count > maxFileBytes {
            return .warning("所选图片超过 25 MB，已跳过")
        }

        return .image(
            ExtractedShareImage(
                id: UUID(),
                filename: normalized.filename,
                mimeType: normalized.mimeType,
                data: normalized.data,
                byteSize: normalized.data.count,
                previewImage: makePreviewImage(from: normalized.data)
            )
        )
    }

    static func processUIImage(
        _ image: UIImage,
        baseFilename: String?,
        index: Int
    ) -> LoadedProviderItem {
        if let pngData = image.pngData() {
            return processImageData(
                pngData,
                baseFilename: baseFilename,
                mimeType: "image/png",
                utTypeIdentifier: UTType.png.identifier,
                index: index
            )
        }
        if let jpegData = image.jpegData(compressionQuality: jpegCompressionQuality) {
            return processImageData(
                jpegData,
                baseFilename: baseFilename,
                mimeType: "image/jpeg",
                utTypeIdentifier: UTType.jpeg.identifier,
                index: index
            )
        }
        return .warning("无法处理所选图片")
    }

    static func extractURL(from item: (any NSSecureCoding)?) -> URL? {
        if let url = item as? URL {
            return url
        }
        if let text = item as? String {
            return URL(string: text.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        if let data = item as? Data,
           let text = String(data: data, encoding: .utf8)
        {
            return URL(string: text.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        return nil
    }

    // MARK: - Private Helpers

    private static func processImageFileUnlocked(
        at url: URL,
        suggestedName: String?,
        contentType: UTType?,
        index: Int
    ) -> LoadedProviderItem {
        let baseName = suggestedName?.isEmpty == false ? suggestedName : url.lastPathComponent
        let rawData: Data
        do {
            rawData = try Data(contentsOf: url, options: [.mappedIfSafe])
        } catch {
            return .warning("读取图片失败：\(error.localizedDescription)")
        }

        let resolvedType = contentType ?? UTType(filenameExtension: url.pathExtension)
        return processImageData(
            rawData,
            baseFilename: baseName,
            mimeType: resolvedType?.preferredMIMEType,
            utTypeIdentifier: resolvedType?.identifier,
            index: index
        )
    }

    private static func makePreviewImage(from data: Data) -> UIImage? {
        guard let source = CGImageSourceCreateWithData(data as CFData, nil) else { return nil }
        let previewOptions: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: maxPreviewPixelSize,
        ]
        return CGImageSourceCreateThumbnailAtIndex(source, 0, previewOptions as CFDictionary)
            .map { UIImage(cgImage: $0) }
    }

    private static func resolveImageFilename(
        baseFilename: String?,
        utTypeIdentifier: String?,
        index: Int
    ) -> String {
        let trimmed = baseFilename?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let ext = utTypeIdentifier.flatMap { UTType($0)?.preferredFilenameExtension }
        if !trimmed.isEmpty {
            if (trimmed as NSString).pathExtension.isEmpty, let ext, !ext.isEmpty {
                return "\(trimmed).\(ext)"
            }
            return trimmed
        }
        if let ext, !ext.isEmpty {
            return "image-\(index).\(ext)"
        }
        return "image-\(index).jpg"
    }

    private static func resolveFilename(
        suggestedName: String?,
        url: URL,
        fallbackStem: String,
        fallbackExtension: String?
    ) -> String {
        let candidate = suggestedName?.trimmingCharacters(in: .whitespacesAndNewlines)
        if let candidate, !candidate.isEmpty {
            let urlExt = url.pathExtension
            if (candidate as NSString).pathExtension.isEmpty, !urlExt.isEmpty {
                return "\(candidate).\(urlExt)"
            }
            return candidate
        }
        if !url.lastPathComponent.isEmpty {
            return url.lastPathComponent
        }
        if let fallbackExtension, !fallbackExtension.isEmpty {
            return "\(fallbackStem).\(fallbackExtension)"
        }
        return fallbackStem
    }

    private static func resolveMIMEType(url: URL, contentType: UTType?) -> String {
        if let mime = contentType?.preferredMIMEType, !mime.isEmpty {
            return mime
        }
        let ext = url.pathExtension
        if !ext.isEmpty, let byExt = UTType(filenameExtension: ext)?.preferredMIMEType, !byExt.isEmpty {
            return byExt
        }
        return "application/octet-stream"
    }
}
