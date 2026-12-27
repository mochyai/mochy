import Foundation

public enum PreviewSource: String, Codable, Equatable, Hashable, Sendable {
    case cloudSpace = "cloud-space"
    case container = "container"
    case attachment = "attachment"
}

public enum PreviewKind: String, Codable, Equatable, Hashable, Sendable {
    case text
    case markdown
    case image
    case pdf
    case audio
    case video
    case unsupported
}

public struct PreviewFile: Equatable, Hashable, Sendable {
    public var source: PreviewSource
    public var id: String
    public var containerId: String?
    public var branchId: String?
    public var ref: String?
    public var name: String
    public var path: String
    public var size: Int64
    public var contentType: String
    public var previewKind: PreviewKind
    public var previewable: Bool

    public init(
        source: PreviewSource,
        id: String,
        containerId: String? = nil,
        branchId: String? = nil,
        ref: String? = nil,
        name: String,
        path: String,
        size: Int64,
        contentType: String,
        previewKind: PreviewKind? = nil,
        previewable: Bool? = nil
    ) {
        let resolvedKind = previewKind ?? FilePreviewRules.inferPreviewKind(name: name, contentType: contentType)
        self.source = source
        self.id = id
        self.containerId = containerId
        self.branchId = branchId
        self.ref = ref
        self.name = name
        self.path = path
        self.size = size
        self.contentType = contentType
        self.previewKind = resolvedKind
        self.previewable = previewable ?? (resolvedKind != .unsupported)
    }

    public init(cloudFile: CloudFile) {
        let kind = FilePreviewRules.normalizePreviewKind(
            cloudFile.previewKind,
            name: cloudFile.name,
            contentType: cloudFile.contentType
        )
        self.init(
            source: .cloudSpace,
            id: cloudFile.id,
            name: cloudFile.name,
            path: cloudFile.path,
            size: cloudFile.size,
            contentType: cloudFile.contentType,
            previewKind: kind,
            previewable: cloudFile.previewable ?? (kind != .unsupported)
        )
    }
}

public struct PreviewChunk: Equatable, Sendable {
    public var bytes: Data
    public var contentType: String
    public var start: Int64
    public var end: Int64
    public var total: Int64

    public init(bytes: Data, contentType: String, start: Int64, end: Int64, total: Int64) {
        self.bytes = bytes
        self.contentType = contentType
        self.start = start
        self.end = end
        self.total = total
    }
}

public struct DecodedPreviewText: Equatable, Sendable {
    public var text: String
    public var encoding: String

    public init(text: String, encoding: String) {
        self.text = text
        self.encoding = encoding
    }
}

public struct PreviewDownloadTarget: Equatable, Sendable {
    public var url: URL
    public var isDirect: Bool
    public var expiresAt: Date?
    public var headers: [String: String]

    public init(url: URL, isDirect: Bool, expiresAt: Date? = nil, headers: [String: String] = [:]) {
        self.url = url
        self.isDirect = isDirect
        self.expiresAt = expiresAt
        self.headers = headers
    }
}

public enum FilePreviewRules {
    public static let textChunkBytes: Int64 = 256 * 1024
    public static let maxTextBytes: Int64 = 2 * 1024 * 1024
    public static let maxBinaryPreviewBytes: Int64 = 50 * 1024 * 1024

    private static let markdownExtensions: Set<String> = ["md", "markdown", "mdown", "mkd"]
    private static let audioExtensions: Set<String> = ["mp3", "wav", "m4a", "aac", "ogg", "opus", "flac"]
    private static let videoExtensions: Set<String> = ["mp4", "mov", "webm", "m4v", "mkv"]
    private static let officeExtensions: Set<String> = ["doc", "docx", "xls", "xlsx", "ppt", "pptx"]
    private static let textExtensions: Set<String> = [
        "txt", "log", "json", "jsonl", "yaml", "yml", "toml", "ini", "conf", "config",
        "csv", "tsv", "xml", "html", "htm", "svg", "css", "scss", "less",
        "js", "jsx", "ts", "tsx", "vue", "py", "go", "rs", "java", "kt", "swift",
        "c", "cc", "cpp", "h", "hpp", "m", "mm", "sh", "bash", "zsh", "sql", "env",
    ]

    public static func inferPreviewKind(name: String, contentType: String) -> PreviewKind {
        let ext = extensionOf(name)
        let normalizedType = contentType
            .lowercased()
            .split(separator: ";", maxSplits: 1)
            .first
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) } ?? ""

        if markdownExtensions.contains(ext) { return .markdown }
        if normalizedType == "application/pdf" || ext == "pdf" { return .pdf }
        if normalizedType.hasPrefix("image/") && normalizedType != "image/svg+xml" { return .image }
        if normalizedType.hasPrefix("audio/") || audioExtensions.contains(ext) { return .audio }
        if normalizedType.hasPrefix("video/") || videoExtensions.contains(ext) { return .video }
        if officeExtensions.contains(ext) { return .unsupported }
        if normalizedType.hasPrefix("text/")
            || normalizedType.contains("json")
            || normalizedType.contains("yaml")
            || normalizedType.contains("xml")
            || normalizedType == "image/svg+xml"
            || textExtensions.contains(ext)
        {
            return .text
        }
        return .unsupported
    }

    public static func normalizePreviewKind(
        _ value: String?,
        name: String,
        contentType: String
    ) -> PreviewKind {
        if let value, let parsed = PreviewKind(rawValue: value) {
            return parsed
        }
        return inferPreviewKind(name: name, contentType: contentType)
    }

    /// Decodes UTF-8 (handling trailing incomplete multi-byte sequences when streaming chunks),
    /// then UTF-16 (with BOM), then GB18030; returns `nil` if bytes cannot be decoded as text.
    public static func decodePreviewText(
        _ data: Data,
        allowTrailingPartial: Bool = false
    ) -> DecodedPreviewText? {
        if data.isEmpty {
            return DecodedPreviewText(text: "", encoding: "utf-8")
        }

        let utf8Slice = allowTrailingPartial ? trimTrailingPartialUTF8(data) : data
        if let strictUTF8 = decodeStrictUTF8(utf8Slice) {
            return DecodedPreviewText(text: strictUTF8, encoding: "utf-8")
        }

        if data.count >= 2 {
            let b0 = data[data.startIndex]
            let b1 = data[data.index(after: data.startIndex)]
            if (b0 == 0xFF && b1 == 0xFE) || (b0 == 0xFE && b1 == 0xFF),
               let utf16 = String(data: data, encoding: .utf16) {
                return DecodedPreviewText(text: utf16, encoding: "utf-16")
            }
        }

        #if canImport(CoreFoundation)
        let gb18030Raw = CFStringConvertEncodingToNSStringEncoding(
            CFStringEncoding(CFStringEncodings.GB_18030_2000.rawValue)
        )
        let gbEncoding = String.Encoding(rawValue: gb18030Raw)
        if let decoded = String(data: data, encoding: gbEncoding) {
            return DecodedPreviewText(text: decoded, encoding: "gb18030")
        }
        #endif

        return nil
    }

    public static func parseContentRange(
        header: String?,
        byteCount: Int64,
        contentLengthHeader: String?,
        requestedStart: Int64,
        knownTotal: Int64? = nil
    ) -> (start: Int64, end: Int64, total: Int64) {
        if let header, let parsed = matchBytesRange(header) {
            return parsed
        }
        let contentLength = contentLengthHeader.flatMap(Int64.init) ?? byteCount
        let end = byteCount == 0 ? requestedStart - 1 : requestedStart + byteCount - 1
        let total = max(contentLength, requestedStart + byteCount, knownTotal ?? 0)
        return (requestedStart, end, total)
    }

    private static func matchBytesRange(_ header: String) -> (Int64, Int64, Int64)? {
        let trimmed = header.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.lowercased().hasPrefix("bytes ") else { return nil }
        let rest = trimmed.dropFirst(6).trimmingCharacters(in: .whitespaces)
        let slashParts = rest.split(separator: "/", maxSplits: 1)
        guard slashParts.count == 2, let total = Int64(slashParts[1]) else { return nil }
        let dashParts = slashParts[0].split(separator: "-", maxSplits: 1)
        guard dashParts.count == 2,
              let start = Int64(dashParts[0]),
              let end = Int64(dashParts[1]) else { return nil }
        return (start, end, total)
    }

    private static func extensionOf(_ name: String) -> String {
        guard let dot = name.lastIndex(of: "."), dot != name.startIndex else { return "" }
        return String(name[name.index(after: dot)...]).lowercased()
    }

    private static func decodeStrictUTF8(_ data: Data) -> String? {
        var decoder = UTF8()
        var iterator = data.makeIterator()
        var scalars: [UnicodeScalar] = []
        scalars.reserveCapacity(data.count)
        while true {
            switch decoder.decode(&iterator) {
            case .scalarValue(let scalar):
                scalars.append(scalar)
            case .emptyInput:
                return String(String.UnicodeScalarView(scalars))
            case .error:
                return nil
            }
        }
    }

    private static func trimTrailingPartialUTF8(_ data: Data) -> Data {
        let count = data.count
        guard count > 0 else { return data }
        let checkLimit = min(count, 4)
        for back in 1...checkLimit {
            let idx = data.index(data.endIndex, offsetBy: -back)
            let byte = data[idx]
            if (byte & 0xC0) == 0x80 {
                continue
            }
            let expectedLen: Int
            if (byte & 0x80) == 0x00 { expectedLen = 1 }
            else if (byte & 0xE0) == 0xC0 { expectedLen = 2 }
            else if (byte & 0xF0) == 0xE0 { expectedLen = 3 }
            else if (byte & 0xF8) == 0xF0 { expectedLen = 4 }
            else { return data }
            if back < expectedLen {
                return data.prefix(count - back)
            }
            return data
        }
        return data
    }
}
