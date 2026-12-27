import Foundation
import MochyCore

/// App-side icon and grouping metadata layered over `MochyCore.MochyToolKind` & `MochyToolNameCatalog`.
typealias FriendlyToolKind = MochyToolKind

extension MochyToolKind {
    var fileGroupType: FileGroupKind? {
        switch self {
        case .fileRead: .read
        case .fileWrite: .write
        case .fileEdit: .edit
        default: nil
        }
    }

    var isHeaderOnly: Bool {
        self == .fileDelete || self == .taskStop
    }
}

enum FileGroupKind: String, Sendable, Equatable {
    case read, write, edit

    var title: String {
        switch self {
        case .read: "读取文件"
        case .write: "写入文件"
        case .edit: "编辑文件"
        }
    }

    var icon: MochyIconName {
        switch self {
        case .read: .fileText
        case .write: .filePlus2
        case .edit: .pencilLine
        }
    }
}

enum FriendlyToolCatalog {
    static func normalizeToolName(_ raw: String) -> String {
        MochyToolNameCatalog.normalize(raw)
    }

    static func classify(normalized: String, args: [String: Any]?) -> FriendlyToolKind {
        MochyToolNameCatalog.classify(
            normalized: normalized,
            action: args?["action"] as? String
        )
    }

    static func identity(
        for kind: FriendlyToolKind,
        normalized: String,
        fallback: String,
        args: [String: Any]?
    ) -> (name: String, icon: MochyIconName, useAgentSymbol: Bool) {
        let action = args?["action"] as? String
        let hasSignalOrStop = ((args?["signal"] as? String)?.isEmpty == false)
            || ((args?["stop"] as? Bool) == true)
        let hasChars = !((args?["chars"] as? String) ?? "").isEmpty
        let isDir = (args?["is_dir"] as? Bool) == true
        let hasSession = !((args?["session_id"] as? String) ?? "").isEmpty

        let name = MochyToolNameCatalog.displayName(
            for: kind,
            normalized: normalized,
            fallback: fallback,
            action: action,
            hasSignalOrStop: hasSignalOrStop,
            hasChars: hasChars,
            isDir: isDir,
            hasSession: hasSession
        )

        let icon: MochyIconName
        let useAgentSymbol: Bool
        switch kind {
        case .todoWrite: (icon, useAgentSymbol) = (.listChecks, false)
        case .command: (icon, useAgentSymbol) = (.terminal, false)
        case .writeStdin: (icon, useAgentSymbol) = (hasSignalOrStop ? .square : .keyboard, false)
        case .fileRead: (icon, useAgentSymbol) = (.fileText, false)
        case .fileWrite: (icon, useAgentSymbol) = (.filePlus2, false)
        case .fileEdit: (icon, useAgentSymbol) = (.pencilLine, false)
        case .grep: (icon, useAgentSymbol) = (.search, false)
        case .glob: (icon, useAgentSymbol) = (.folderSearch, false)
        case .ls, .cloudTree: (icon, useAgentSymbol) = (.folderTree, false)
        case .webFetch, .preview: (icon, useAgentSymbol) = (.globe, false)
        case .webSearch: (icon, useAgentSymbol) = (.search, false)
        case .fileTransfer:
            if normalized == "cloud_pull" { (icon, useAgentSymbol) = (.cloudDownload, false) }
            else if normalized == "cloud_push" { (icon, useAgentSymbol) = (.cloudUpload, false) }
            else { (icon, useAgentSymbol) = (.copy, false) }
        case .fileMove: (icon, useAgentSymbol) = (.arrowRight, false)
        case .fileDelete: (icon, useAgentSymbol) = (.trash2, false)
        case .downloadUrl: (icon, useAgentSymbol) = (.link, false)
        case .fileInfo: (icon, useAgentSymbol) = (.cloud, false)
        case .environmentSwitch:
            let target = (args?["environment_id"] as? String) ?? (args?["id"] as? String) ?? ""
            (icon, useAgentSymbol) = (target.hasPrefix("m-") ? .laptop : .server, false)
        case .queryEnvironments: (icon, useAgentSymbol) = (.layers, false)
        case .activateSkill: (icon, useAgentSymbol) = (.zap, false)
        case .taskStop: (icon, useAgentSymbol) = (.square, false)
        case .askUser: (icon, useAgentSymbol) = (.messageQuestion, false)
        case .agent: (icon, useAgentSymbol) = (.messageSquare, true)
        case .listSessions: (icon, useAgentSymbol) = (.layoutList, false)
        case .readSession: (icon, useAgentSymbol) = (.bookOpenText, false)
        case .sendMessage: (icon, useAgentSymbol) = (.messageSquare, false)
        case .monitor, .monitorList, .monitorOutput: (icon, useAgentSymbol) = (.eye, false)
        case .generateImage: (icon, useAgentSymbol) = (.image, false)
        case .raw: (icon, useAgentSymbol) = (.settings2, false)
        }
        return (name, icon, useAgentSymbol)
    }
}
