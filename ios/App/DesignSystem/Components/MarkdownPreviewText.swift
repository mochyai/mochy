import Foundation

/// Strips lightweight inline Markdown formatting so sidebar snippets and conversation map cards
/// render clean prose instead of raw `###`, `` `code` ``, or `**bold**` markers.
enum MarkdownPreviewText {
    static func plain(_ raw: String) -> String {
        var text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return "" }

        // Remove fenced code markers and heading / blockquote prefixes per line.
        text = text.replacingOccurrences(of: "```[a-zA-Z0-9_-]*", with: " ", options: .regularExpression)
        text = text.replacingOccurrences(of: "(?m)^\\s{0,3}(?:#{1,6}|>)\\s+", with: "", options: .regularExpression)
        // Markdown links [label](url) -> label
        text = text.replacingOccurrences(of: "\\[([^\\]]+)\\]\\([^)]+\\)", with: "$1", options: .regularExpression)
        // Inline emphasis & code delimiters
        text = text.replacingOccurrences(of: "\\*\\*|__|~~|`", with: "", options: .regularExpression)
        // Collapse consecutive whitespace / newlines into single spaces
        text = text.replacingOccurrences(of: "\\s+", with: " ", options: .regularExpression)
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
