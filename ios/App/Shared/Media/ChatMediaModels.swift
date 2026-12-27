import Foundation
import MochyCore
import SwiftUI
import UIKit

/// Port of `web/src/components/chat/image/imageShape.ts` & `imageCapabilities.ts`.
enum ChatImageShape {
    /// Beyond this ratio of long to short side an image is cropped to it in the conversation.
    static let maxShownRatio: CGFloat = 2.5
    /// Minimum touchable frame when both natural dimensions are under 48pt.
    static let minFrame: CGFloat = 48
    /// Maximum single-image box edge in pt (`min(240pt, 80cqw)`).
    static let maxBoxCap: CGFloat = 240
    /// Number of images above which the vertical tilted 3-card pile activates.
    static let foldAfter = 3

    enum CropKind: Equatable, Sendable {
        case tall
        case wide

        var badgeText: String {
            switch self {
            case .tall: "长图"
            case .wide: "全景"
            }
        }
    }

    static func croppedShape(width: CGFloat, height: CGFloat) -> CropKind? {
        guard width > 0, height > 0 else { return nil }
        if width / height > maxShownRatio { return .wide }
        if height / width > maxShownRatio { return .tall }
        return nil
    }

    static func shownRatio(_ ratio: CGFloat) -> CGFloat {
        min(maxShownRatio, max(1 / maxShownRatio, ratio))
    }

    static func aspectRatioValue(_ raw: String?) -> CGFloat {
        guard let raw else { return 1 }
        let parts = raw.split(separator: ":").map { $0.trimmingCharacters(in: .whitespaces) }
        guard parts.count == 2,
              let w = Double(parts[0]),
              let h = Double(parts[1]),
              w > 0, h > 0 else {
            return 1
        }
        return CGFloat(w / h)
    }

    struct LayoutMetrics: Equatable {
        let boxSize: CGSize
        let crop: CropKind?
        let isSmallCentered: Bool
        let nativeSize: CGSize
    }

    static func layoutMetrics(
        naturalSize: CGSize,
        maxBox: CGFloat,
        displayScale: CGFloat = 2.0
    ) -> LayoutMetrics {
        let box = max(minFrame, min(maxBoxCap, maxBox))
        guard naturalSize.width > 0, naturalSize.height > 0 else {
            return LayoutMetrics(
                boxSize: CGSize(width: min(box, 140), height: min(box, 140)),
                crop: nil,
                isSmallCentered: false,
                nativeSize: .zero
            )
        }

        let scale = max(1, displayScale)
        let ptW = naturalSize.width / scale
        let ptH = naturalSize.height / scale

        if ptW < minFrame && ptH < minFrame {
            return LayoutMetrics(
                boxSize: CGSize(width: minFrame, height: minFrame),
                crop: nil,
                isSmallCentered: true,
                nativeSize: CGSize(width: max(1, ptW), height: max(1, ptH))
            )
        }

        if let crop = croppedShape(width: naturalSize.width, height: naturalSize.height) {
            switch crop {
            case .wide:
                let targetW = min(box, ptW)
                let targetH = max(minFrame, targetW / maxShownRatio)
                return LayoutMetrics(
                    boxSize: CGSize(width: targetW, height: targetH),
                    crop: .wide,
                    isSmallCentered: false,
                    nativeSize: CGSize(width: ptW, height: ptH)
                )
            case .tall:
                let targetH = min(box, ptH)
                let targetW = max(minFrame, targetH / maxShownRatio)
                return LayoutMetrics(
                    boxSize: CGSize(width: targetW, height: targetH),
                    crop: .tall,
                    isSmallCentered: false,
                    nativeSize: CGSize(width: ptW, height: ptH)
                )
            }
        }

        let ratio = naturalSize.width / naturalSize.height
        let fittedW: CGFloat
        let fittedH: CGFloat
        if ptW <= box && ptH <= box {
            fittedW = max(minFrame, ptW)
            fittedH = max(minFrame, ptH)
        } else if ratio >= 1 {
            fittedW = box
            fittedH = max(minFrame, box / ratio)
        } else {
            fittedH = box
            fittedW = max(minFrame, box * ratio)
        }
        return LayoutMetrics(
            boxSize: CGSize(width: fittedW, height: fittedH),
            crop: nil,
            isSmallCentered: false,
            nativeSize: CGSize(width: ptW, height: ptH)
        )
    }

    static func skeletonSize(aspectRatio: String?, maxBox: CGFloat) -> CGSize {
        let box = max(minFrame, min(maxBoxCap, maxBox))
        let ratio = shownRatio(aspectRatioValue(aspectRatio))
        if ratio >= 1 {
            return CGSize(width: box, height: max(minFrame, box / ratio))
        }
        return CGSize(width: max(minFrame, box * ratio), height: box)
    }
}

// MARK: - Image Generation Params & Metadata

public struct ChatImageParams: Codable, Equatable, Hashable, Sendable {
    public var aspectRatio: String?
    public var resolution: String?
    public var quality: String?
    public var background: String?
    public var n: Int?

    public init(
        aspectRatio: String? = nil,
        resolution: String? = nil,
        quality: String? = nil,
        background: String? = nil,
        n: Int? = nil
    ) {
        self.aspectRatio = aspectRatio
        self.resolution = resolution
        self.quality = quality
        self.background = background
        self.n = n
    }

    public var activeCount: Int {
        var count = 0
        if aspectRatio != nil { count += 1 }
        if resolution != nil { count += 1 }
        if quality != nil { count += 1 }
        if background != nil { count += 1 }
        if let n, n > 0 { count += 1 }
        return count
    }

    public var summaryText: String {
        var parts: [String] = []
        if let aspectRatio, !aspectRatio.isEmpty { parts.append(aspectRatio) }
        if let resolution, !resolution.isEmpty { parts.append(resolution) }
        if let quality, !quality.isEmpty { parts.append(quality) }
        if let background, !background.isEmpty { parts.append(Self.backgroundLabel(background)) }
        if let n, n > 0 { parts.append("\(n)张") }
        return parts.joined(separator: " · ")
    }

    public var compactSummary: String {
        if activeCount == 0 { return "" }
        if activeCount == 1 { return summaryText }
        return "\(activeCount) 项"
    }

    public static func backgroundLabel(_ value: String) -> String {
        switch value {
        case "opaque": "不透明"
        case "transparent": "透明"
        default: value
        }
    }

    public static let maxImageCount = 4

    public static func maxOutputs(for caps: ImageCapabilities?) -> Int {
        guard let maxN = caps?.maxN, maxN > 0 else { return 1 }
        return max(1, min(maxImageCount, maxN))
    }

    public static func hasOptions(for caps: ImageCapabilities?) -> Bool {
        guard let caps else { return false }
        return !(caps.aspectRatios ?? []).isEmpty
            || !(caps.resolutions ?? []).isEmpty
            || !(caps.qualities ?? []).isEmpty
            || !(caps.backgrounds ?? []).isEmpty
            || maxOutputs(for: caps) > 1
    }

    public func sanitized(for caps: ImageCapabilities?) -> ChatImageParams {
        guard let caps else { return ChatImageParams() }
        var clean = ChatImageParams()
        if let aspectRatio, caps.aspectRatios?.contains(aspectRatio) == true { clean.aspectRatio = aspectRatio }
        if let resolution, caps.resolutions?.contains(resolution) == true { clean.resolution = resolution }
        if let quality, caps.qualities?.contains(quality) == true { clean.quality = quality }
        if let background, caps.backgrounds?.contains(background) == true { clean.background = background }
        let maxN = Self.maxOutputs(for: caps)
        if maxN > 1, let n, n >= 1, n <= maxN { clean.n = n }
        return clean
    }
}

public struct ChatImageGenMeta: Equatable, Hashable, Sendable {
    public var model: String?
    public var modelName: String?
    public var params: ChatImageParams?
    public var revisedPrompt: String?
    public var oversizedCount: Int?
    public var requestedCount: Int?
    public var pureImage: Bool

    public init(
        model: String? = nil,
        modelName: String? = nil,
        params: ChatImageParams? = nil,
        revisedPrompt: String? = nil,
        oversizedCount: Int? = nil,
        requestedCount: Int? = nil,
        pureImage: Bool = false
    ) {
        self.model = model
        self.modelName = modelName
        self.params = params
        self.revisedPrompt = revisedPrompt
        self.oversizedCount = oversizedCount
        self.requestedCount = requestedCount
        self.pureImage = pureImage
    }
}

public enum ImageLightboxSource: String, Equatable, Hashable, Sendable {
    case assistant
    case user
    case toolRead = "tool_read"
    case composer
}

public struct ChatMediaItem: Identifiable, Equatable, Hashable, Sendable {
    public let id: String
    public let kind: String
    public var url: String?
    public let inlineBase64: String?
    public let localData: Data?
    public let ref: String?
    public let sourceRef: String?
    public let quotedRef: String?
    public let filename: String?
    public let mimeType: String
    public let size: Int64?
    public let deleted: Bool

    public init(attachment: MessageAttachment) {
        self.id = attachment.id
        self.kind = attachment.kind
        self.url = attachment.url
        self.inlineBase64 = attachment.inlineBase64
        self.localData = nil
        self.ref = attachment.ref
        self.sourceRef = attachment.sourceRef
        self.quotedRef = attachment.quotedRef
        self.filename = attachment.filename
        self.mimeType = attachment.mimeType
        self.size = attachment.size
        self.deleted = attachment.deleted
    }

    public init(
        id: String,
        kind: String = "image",
        url: String? = nil,
        inlineBase64: String? = nil,
        localData: Data? = nil,
        ref: String? = nil,
        sourceRef: String? = nil,
        quotedRef: String? = nil,
        filename: String? = nil,
        mimeType: String = "image/jpeg",
        size: Int64? = nil,
        deleted: Bool = false
    ) {
        self.id = id
        self.kind = kind
        self.url = url
        self.inlineBase64 = inlineBase64
        self.localData = localData
        self.ref = ref
        self.sourceRef = sourceRef
        self.quotedRef = quotedRef
        self.filename = filename
        self.mimeType = mimeType
        self.size = size
        self.deleted = deleted
    }

    public var isImage: Bool {
        if kind == "file" { return false }
        if kind == "image" { return true }
        return mimeType.lowercased().hasPrefix("image/")
    }

    public var quotableAttachmentRef: String? {
        guard !deleted else { return nil }
        if let sourceRef, !sourceRef.isEmpty { return sourceRef }
        if let ref, !ref.isEmpty { return ref }
        if let quotedRef, !quotedRef.isEmpty { return quotedRef }
        return nil
    }

    public var cacheKey: String {
        if let ref, !ref.isEmpty { return "ref:\(ref)" }
        if let url, !url.isEmpty { return "url:\(url)" }
        return "id:\(id)"
    }
}
