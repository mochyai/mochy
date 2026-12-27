import Foundation

/// Streaming-aware JSON lexer preserving every raw character for `ToolSourceLayoutEngine`.
enum ToolSourceJsonLexer {
    struct ToolJsonToken: Sendable {
        enum ToolJsonTokenKind: Sendable { case key, string, number, literal, open, close, colon, comma, space }
        var kind: ToolJsonTokenKind
        var text: String
        var open: Bool = false
    }

    enum ToolJsonLexStatus: Sendable { case complete, prefix, invalid }

    static func lex(_ text: String) -> ([ToolJsonToken], ToolJsonLexStatus) {
        let chars = Array(text)
        let n = chars.count
        var i = 0
        var tokens: [ToolJsonToken] = []
        var stack: [Character] = []
        enum ToolJsonExpect { case value, valueOrClose, key, keyOrClose, colon, commaOrClose }
        var expected: ToolJsonExpect = .value
        var rootCompleted = false

        while i < n {
            let ch = chars[i]
            if ch == " " || ch == "\n" || ch == "\t" || ch == "\r" {
                let start = i
                while i < n && (chars[i] == " " || chars[i] == "\n" || chars[i] == "\t" || chars[i] == "\r") { i += 1 }
                tokens.append(ToolJsonToken(kind: .space, text: String(chars[start..<i])))
                continue
            }
            guard !rootCompleted else { return (tokens, .invalid) }

            if ch == "\"" {
                guard expected == .value || expected == .valueOrClose || expected == .key || expected == .keyOrClose else {
                    return (tokens, .invalid)
                }
                let start = i
                i += 1
                var isOpen = true
                while i < n {
                    let c = chars[i]
                    if c == "\"" { i += 1; isOpen = false; break }
                    if c == "\\" {
                        i += 1
                        if i >= n { break }
                        if chars[i] == "u" {
                            if n - (i + 1) < 4 { i = n; break }
                            i += 5
                        } else {
                            i += 1
                        }
                    } else if c.unicodeScalars.first.map({ $0.value < 0x20 }) == true {
                        return (tokens, .invalid)
                    } else {
                        i += 1
                    }
                }
                let isKey = expected == .key || expected == .keyOrClose
                tokens.append(ToolJsonToken(kind: isKey ? .key : .string, text: String(chars[start..<i]), open: isOpen))
                if isOpen { return (tokens, .prefix) }
                if isKey { expected = .colon } else { if stack.isEmpty { rootCompleted = true }; expected = .commaOrClose }
                continue
            }

            if ch == "{" || ch == "[" {
                guard expected == .value || expected == .valueOrClose else { return (tokens, .invalid) }
                stack.append(ch)
                tokens.append(ToolJsonToken(kind: .open, text: String(ch)))
                expected = ch == "{" ? .keyOrClose : .valueOrClose
                i += 1
                continue
            }

            if ch == "}" || ch == "]" {
                let matching: Character = ch == "}" ? "{" : "["
                let allowed = stack.last == matching && (
                    expected == .commaOrClose ||
                    (ch == "}" && expected == .keyOrClose) ||
                    (ch == "]" && expected == .valueOrClose)
                )
                guard allowed else { return (tokens, .invalid) }
                stack.removeLast()
                tokens.append(ToolJsonToken(kind: .close, text: String(ch)))
                i += 1
                if stack.isEmpty { rootCompleted = true }
                expected = .commaOrClose
                continue
            }

            if ch == ":" {
                guard expected == .colon else { return (tokens, .invalid) }
                tokens.append(ToolJsonToken(kind: .colon, text: ":"))
                expected = .value
                i += 1
                continue
            }

            if ch == "," {
                guard expected == .commaOrClose, !stack.isEmpty else { return (tokens, .invalid) }
                tokens.append(ToolJsonToken(kind: .comma, text: ","))
                expected = stack.last == "{" ? .key : .value
                i += 1
                continue
            }

            guard expected == .value || expected == .valueOrClose else { return (tokens, .invalid) }

            if ch == "-" || (ch >= "0" && ch <= "9") {
                let start = i
                if ch == "-" { i += 1 }
                if i >= n {
                    tokens.append(ToolJsonToken(kind: .number, text: String(chars[start..<i])))
                    return (tokens, .prefix)
                }
                while i < n && (chars[i].isNumber || chars[i] == "." || chars[i] == "e" || chars[i] == "E" || chars[i] == "+" || chars[i] == "-") {
                    i += 1
                }
                tokens.append(ToolJsonToken(kind: .number, text: String(chars[start..<i])))
                if stack.isEmpty { rootCompleted = true }
                expected = .commaOrClose
                continue
            }

            let rest = String(chars[i...])
            if let lit = ["true", "false", "null"].first(where: { rest.hasPrefix($0) }) {
                tokens.append(ToolJsonToken(kind: .literal, text: lit))
                i += lit.count
                if stack.isEmpty { rootCompleted = true }
                expected = .commaOrClose
                continue
            }
            if ["true", "false", "null"].contains(where: { $0.hasPrefix(rest) }) {
                tokens.append(ToolJsonToken(kind: .literal, text: rest))
                return (tokens, .prefix)
            }
            return (tokens, .invalid)
        }
        return (tokens, rootCompleted ? .complete : .prefix)
    }
}
