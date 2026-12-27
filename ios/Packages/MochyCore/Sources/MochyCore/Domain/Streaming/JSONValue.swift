import Foundation

/// Any JSON value container for preserving arbitrary AG-UI metadata and display blobs cleanly in Swift 6.
public enum JSONValue: Codable, Equatable, Hashable, Sendable {
    case null
    case bool(Bool)
    case int(Int64)
    case double(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            self = .null
            return
        }
        if let b: Bool = Self.decodeVariant(from: container) { self = .bool(b); return }
        if let i: Int64 = Self.decodeVariant(from: container) { self = .int(i); return }
        if let d: Double = Self.decodeVariant(from: container) { self = .double(d); return }
        if let s: String = Self.decodeVariant(from: container) { self = .string(s); return }
        if let arr: [JSONValue] = Self.decodeVariant(from: container) { self = .array(arr); return }
        if let obj: [String: JSONValue] = Self.decodeVariant(from: container) { self = .object(obj); return }
        self = .null
    }

    private static func decodeVariant<T: Decodable>(from container: SingleValueDecodingContainer) -> T? {
        do {
            return try container.decode(T.self)
        } catch {
            return nil
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .null:
            try container.encodeNil()
        case .bool(let b):
            try container.encode(b)
        case .int(let i):
            try container.encode(i)
        case .double(let d):
            try container.encode(d)
        case .string(let s):
            try container.encode(s)
        case .array(let arr):
            try container.encode(arr)
        case .object(let obj):
            try container.encode(obj)
        }
    }

    public var stringValue: String? {
        if case .string(let s) = self { return s }
        return nil
    }

    public var intValue: Int? {
        switch self {
        case .int(let i): return Int(i)
        case .double(let d): return Int(d)
        default: return nil
        }
    }

    public var int64Value: Int64? {
        switch self {
        case .int(let i): return i
        case .double(let d): return Int64(d)
        default: return nil
        }
    }

    public var boolValue: Bool? {
        if case .bool(let b) = self { return b }
        return nil
    }

    public var objectValue: [String: JSONValue]? {
        if case .object(let obj) = self { return obj }
        return nil
    }

    public var arrayValue: [JSONValue]? {
        if case .array(let arr) = self { return arr }
        return nil
    }

    public func toJSONString() -> String? {
        switch self {
        case .null:
            return "null"
        case .bool(let b):
            return b ? "true" : "false"
        case .int(let i):
            return String(i)
        case .double(let d):
            guard d.isFinite else { return nil }
            return String(d)
        case .string(let s):
            return Self.escapeJSONString(s)
        case .array(let arr):
            var parts: [String] = []
            parts.reserveCapacity(arr.count)
            for item in arr {
                guard let encoded = item.toJSONString() else { return nil }
                parts.append(encoded)
            }
            return "[" + parts.joined(separator: ",") + "]"
        case .object(let obj):
            var parts: [String] = []
            parts.reserveCapacity(obj.count)
            for key in obj.keys.sorted() {
                guard let value = obj[key], let encoded = value.toJSONString() else { return nil }
                parts.append("\(Self.escapeJSONString(key)):\(encoded)")
            }
            return "{" + parts.joined(separator: ",") + "}"
        }
    }

    static func fromFoundationObject(_ raw: Any) -> JSONValue {
        if raw is NSNull { return .null }
        if let num = raw as? NSNumber {
            if CFGetTypeID(num) == CFBooleanGetTypeID() {
                return .bool(num.boolValue)
            }
            if CFNumberIsFloatType(num) {
                return .double(num.doubleValue)
            }
            return .int(num.int64Value)
        }
        if let str = raw as? String { return .string(str) }
        if let arr = raw as? [Any] { return .array(arr.map(fromFoundationObject)) }
        if let dict = raw as? [String: Any] {
            return .object(dict.mapValues(fromFoundationObject))
        }
        return .null
    }

    private static func escapeJSONString(_ value: String) -> String {
        var out = "\""
        out.reserveCapacity(value.count + 2)
        for scalar in value.unicodeScalars {
            switch scalar {
            case "\"": out += "\\\""
            case "\\": out += "\\\\"
            case "\u{0008}": out += "\\b"
            case "\u{000C}": out += "\\f"
            case "\n": out += "\\n"
            case "\r": out += "\\r"
            case "\t": out += "\\t"
            default:
                if scalar.value < 0x20 {
                    out += String(format: "\\u%04x", scalar.value)
                } else {
                    out.unicodeScalars.append(scalar)
                }
            }
        }
        out.append("\"")
        return out
    }
}
