import Foundation

/// Pure RFC 8259 JSON string decoding helper for tool source inspection views.
public enum ToolSourceDecoding {
    /// Decodes a quoted JSON string literal (for example `"line1\\nline2"`) into its unescaped
    /// Swift string value. Returns `nil` if `raw` is not a valid JSON string literal.
    public static func unescapeJSONString(_ raw: String) -> String? {
        let scalars = Array(raw.unicodeScalars)
        guard scalars.count >= 2, scalars.first == "\"", scalars.last == "\"" else {
            return nil
        }

        var output = String.UnicodeScalarView()
        output.reserveCapacity(scalars.count - 2)

        var idx = 1
        let end = scalars.count - 1
        while idx < end {
            let scalar = scalars[idx]
            if scalar == "\"" {
                return nil
            }
            if scalar.value < 0x20 {
                return nil
            }
            if scalar == "\\" {
                idx += 1
                guard idx < end else { return nil }
                let esc = scalars[idx]
                idx += 1
                switch esc {
                case "\"": output.append("\"")
                case "\\": output.append("\\")
                case "/": output.append("/")
                case "b": output.append("\u{0008}")
                case "f": output.append("\u{000C}")
                case "n": output.append("\n")
                case "r": output.append("\r")
                case "t": output.append("\t")
                case "u":
                    guard let high = parseHex4(scalars, from: idx, end: end) else { return nil }
                    idx += 4
                    if (0xD800...0xDBFF).contains(high) {
                        guard idx + 6 <= end,
                              scalars[idx] == "\\",
                              scalars[idx + 1] == "u",
                              let low = parseHex4(scalars, from: idx + 2, end: end),
                              (0xDC00...0xDFFF).contains(low) else {
                            return nil
                        }
                        idx += 6
                        let combined = 0x10000 + ((UInt32(high - 0xD800) << 10) | UInt32(low - 0xDC00))
                        guard let unicode = UnicodeScalar(combined) else { return nil }
                        output.append(unicode)
                    } else if (0xDC00...0xDFFF).contains(high) {
                        return nil
                    } else {
                        guard let unicode = UnicodeScalar(high) else { return nil }
                        output.append(unicode)
                    }
                default:
                    return nil
                }
            } else {
                output.append(scalar)
                idx += 1
            }
        }
        return String(output)
    }

    private static func parseHex4(_ scalars: [UnicodeScalar], from start: Int, end: Int) -> UInt16? {
        guard start + 4 <= end else { return nil }
        var value: UInt16 = 0
        for offset in 0..<4 {
            let v = scalars[start + offset].value
            let digit: UInt16
            switch v {
            case 0x30...0x39: digit = UInt16(v - 0x30)
            case 0x41...0x46: digit = UInt16(v - 0x41 + 10)
            case 0x61...0x66: digit = UInt16(v - 0x61 + 10)
            default: return nil
            }
            value = (value << 4) | digit
        }
        return value
    }
}
