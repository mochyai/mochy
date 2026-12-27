import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

public struct NormalizedChatImage: Equatable, Sendable {
    public let data: Data
    public let mimeType: String
    public let filename: String
    public let wasTranscoded: Bool

    public init(data: Data, mimeType: String, filename: String, wasTranscoded: Bool) {
        self.data = data
        self.mimeType = mimeType
        self.filename = filename
        self.wasTranscoded = wasTranscoded
    }
}

public enum ChatImageError: LocalizedError, Equatable, Sendable {
    case unsupportedType(String)
    case emptyData
    case transcodeFailed

    public var errorDescription: String? {
        switch self {
        case .unsupportedType:
            return ChatImageNormalizer.refusalMessage
        case .emptyData:
            return "图片内容为空"
        case .transcodeFailed:
            return "无法将 HEIC/HEIF 图片转换为 JPEG"
        }
    }
}

public enum ChatImageNormalizer {
    public static let supportedMIMETypes: [String] = [
        "image/png",
        "image/jpeg",
        "image/webp",
        "image/gif",
    ]

    public static let refusalMessage = "只支持 PNG、JPEG、WebP、GIF 图片"

    private static let extensionToMIME: [String: String] = [
        "png": "image/png",
        "jpg": "image/jpeg",
        "jpeg": "image/jpeg",
        "webp": "image/webp",
        "gif": "image/gif",
    ]

    private static let heicMIMETypes: Set<String> = [
        "image/heic",
        "image/heif",
        "image/heic-sequence",
        "image/heif-sequence",
    ]

    private static let heicExtensions: Set<String> = ["heic", "heif"]

    /// Normalizes a MIME type header (strips parameters, trims, lowercases) and returns it if accepted by Mochy.
    public static func acceptedMIME(_ rawMIME: String?) -> String? {
        guard let bare = bareMIME(rawMIME) else { return nil }
        return supportedMIMETypes.contains(bare) ? bare : nil
    }

    /// Resolves a chat image MIME type using MIME first (if non-empty), else filename extension.
    public static func resolveChatImageMIME(mimeType: String?, filename: String) -> String? {
        if let raw = mimeType?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty {
            return acceptedMIME(raw)
        }
        return extensionToMIME[fileExtension(filename)]
    }

    public static func isHEICOrHEIF(
        mimeType: String? = nil,
        filename: String = "",
        utTypeIdentifier: String? = nil
    ) -> Bool {
        if let utTypeIdentifier {
            let lower = utTypeIdentifier.lowercased()
            if lower == UTType.heic.identifier || lower == UTType.heif.identifier
                || lower == "public.heic" || lower == "public.heif" {
                return true
            }
        }
        if let bare = bareMIME(mimeType), heicMIMETypes.contains(bare) {
            return true
        }
        if (mimeType?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
            && heicExtensions.contains(fileExtension(filename)) {
            return true
        }
        return false
    }

    /// Validates supported chat image types, transcodes HEIC/HEIF in memory to JPEG, and optionally
    /// downsamples oversized still images to fit within `maxPixelDimension` (preserving multi-frame GIFs).
    public static func normalize(
        data: Data,
        filename: String,
        mimeType: String? = nil,
        utTypeIdentifier: String? = nil,
        jpegQuality: CGFloat = 0.9,
        maxPixelDimension: Int? = nil
    ) throws -> NormalizedChatImage {
        guard !data.isEmpty else {
            throw ChatImageError.emptyData
        }

        if isHEICOrHEIF(mimeType: mimeType, filename: filename, utTypeIdentifier: utTypeIdentifier) {
            let jpegData = try transcodeHEIC(
                data: data,
                quality: jpegQuality,
                maxPixelDimension: maxPixelDimension
            )
            return NormalizedChatImage(
                data: jpegData,
                mimeType: "image/jpeg",
                filename: replacingExtension(filename, with: "jpg"),
                wasTranscoded: true
            )
        }

        if let accepted = resolveChatImageMIME(mimeType: mimeType, filename: filename) {
            if let maxDim = maxPixelDimension, maxDim > 0,
               let source = CGImageSourceCreateWithData(data as CFData, nil) {
                if accepted == "image/gif", CGImageSourceGetCount(source) > 1 {
                    return NormalizedChatImage(
                        data: data,
                        mimeType: accepted,
                        filename: filename,
                        wasTranscoded: false
                    )
                }
                let props = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any]
                let width = (props?[kCGImagePropertyPixelWidth] as? NSNumber)?.intValue ?? 0
                let height = (props?[kCGImagePropertyPixelHeight] as? NSNumber)?.intValue ?? 0
                if max(width, height) > maxDim {
                    let sourceHasAlpha = (props?[kCGImagePropertyHasAlpha] as? Bool) == true
                    let allowPNG = (accepted == "image/png" || accepted == "image/webp") && sourceHasAlpha
                    let result = try downsampleAndEncode(
                        source: source,
                        allowPNG: allowPNG,
                        jpegQuality: jpegQuality,
                        maxPixelDimension: maxDim
                    )
                    return NormalizedChatImage(
                        data: result.data,
                        mimeType: result.mimeType,
                        filename: replacingExtension(filename, with: result.ext),
                        wasTranscoded: true
                    )
                }
            }
            return NormalizedChatImage(
                data: data,
                mimeType: accepted,
                filename: filename,
                wasTranscoded: false
            )
        }

        // Check ImageIO container type as fallback for untyped HEIC/HEIF blobs.
        if let source = CGImageSourceCreateWithData(data as CFData, nil),
           let sourceType = CGImageSourceGetType(source) as String?,
           isHEICOrHEIF(utTypeIdentifier: sourceType) {
            let jpegData = try transcodeHEIC(
                data: data,
                quality: jpegQuality,
                maxPixelDimension: maxPixelDimension
            )
            return NormalizedChatImage(
                data: jpegData,
                mimeType: "image/jpeg",
                filename: replacingExtension(filename, with: "jpg"),
                wasTranscoded: true
            )
        }

        throw ChatImageError.unsupportedType(mimeType ?? filename)
    }

    private static func transcodeHEIC(
        data: Data,
        quality: CGFloat,
        maxPixelDimension: Int?
    ) throws -> Data {
        if let maxDim = maxPixelDimension, maxDim > 0 {
            guard let source = CGImageSourceCreateWithData(data as CFData, nil) else {
                throw ChatImageError.transcodeFailed
            }
            return try downsampleAndEncode(
                source: source,
                allowPNG: false,
                jpegQuality: quality,
                maxPixelDimension: maxDim
            ).data
        }
        return try transcodeToJPEG(data: data, quality: quality)
    }

    private static func downsampleAndEncode(
        source: CGImageSource,
        allowPNG: Bool,
        jpegQuality: CGFloat,
        maxPixelDimension: Int
    ) throws -> (data: Data, mimeType: String, ext: String) {
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: maxPixelDimension,
        ]
        guard let cgImage = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else {
            throw ChatImageError.transcodeFailed
        }
        let usePNG = allowPNG && imageHasAlphaChannel(cgImage)
        let targetType: UTType = usePNG ? .png : .jpeg
        let output = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(
            output as CFMutableData,
            targetType.identifier as CFString,
            1,
            nil
        ) else {
            throw ChatImageError.transcodeFailed
        }
        let properties: CFDictionary? = usePNG
            ? nil
            : ([kCGImageDestinationLossyCompressionQuality: max(0.1, min(1.0, jpegQuality))] as CFDictionary)
        CGImageDestinationAddImage(destination, cgImage, properties)
        guard CGImageDestinationFinalize(destination) else {
            throw ChatImageError.transcodeFailed
        }
        return (
            data: output as Data,
            mimeType: usePNG ? "image/png" : "image/jpeg",
            ext: usePNG ? "png" : "jpg"
        )
    }

    private static func imageHasAlphaChannel(_ cgImage: CGImage) -> Bool {
        switch cgImage.alphaInfo {
        case .first, .last, .premultipliedFirst, .premultipliedLast, .alphaOnly:
            return true
        case .none, .noneSkipFirst, .noneSkipLast:
            return false
        @unknown default:
            return false
        }
    }

    public static func transcodeToJPEG(data: Data, quality: CGFloat = 0.9) throws -> Data {
        guard let source = CGImageSourceCreateWithData(data as CFData, nil),
              let cgImage = CGImageSourceCreateImageAtIndex(source, 0, nil) else {
            throw ChatImageError.transcodeFailed
        }
        let output = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(
            output as CFMutableData,
            UTType.jpeg.identifier as CFString,
            1,
            nil
        ) else {
            throw ChatImageError.transcodeFailed
        }
        var properties: [CFString: Any] = [
            kCGImageDestinationLossyCompressionQuality: max(0.1, min(1.0, quality)),
        ]
        // Preserve EXIF orientation when present on the source image.
        if let sourceProps = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
           let orientation = sourceProps[kCGImagePropertyOrientation] {
            properties[kCGImagePropertyOrientation] = orientation
        }
        CGImageDestinationAddImage(destination, cgImage, properties as CFDictionary)
        guard CGImageDestinationFinalize(destination) else {
            throw ChatImageError.transcodeFailed
        }
        return output as Data
    }

    private static func bareMIME(_ raw: String?) -> String? {
        guard let raw else { return nil }
        let bare = raw.split(separator: ";", maxSplits: 1).first?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() ?? ""
        return bare.isEmpty ? nil : bare
    }

    private static func fileExtension(_ name: String) -> String {
        guard let dot = name.lastIndex(of: "."), dot != name.startIndex else { return "" }
        return String(name[name.index(after: dot)...]).lowercased()
    }

    private static func replacingExtension(_ filename: String, with ext: String) -> String {
        guard let dot = filename.lastIndex(of: "."), dot != filename.startIndex else {
            return filename.isEmpty ? "photo.\(ext)" : "\(filename).\(ext)"
        }
        return "\(filename[..<dot]).\(ext)"
    }
}
