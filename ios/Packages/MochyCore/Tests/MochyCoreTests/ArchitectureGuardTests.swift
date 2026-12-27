import Foundation
import XCTest

/// Mechanical architectural boundary guard for the iOS layer topology:
/// L0 Domain -> L1 Transport/Persistence -> L2 Stores -> L2.1 Composition Root -> L2.5 LiveActivity -> L3 DesignSystem/Shared -> L4 Features.
final class ArchitectureGuardTests: XCTestCase {
    private static let allowedFeatureEdges: Set<String> = []

    private var iosRoot: URL {
        FixtureLoader.repoURL("ios")
    }

    // MARK: - Rule 1: L0 Domain Purity

    func testDomainLayerHasNoNetworkingPersistenceTransportOrStoreReferences() throws {
        let domainFiles = swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Domain")
        let transportTypes = topLevelTypeNames(in: swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Transport"))
        let storeTypes = topLevelTypeNames(in: swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Stores"))
        let forbidden = transportTypes
            .union(storeTypes)
            .union(["URLSession", "URLRequest", "URLSessionWebSocketTask", "UserDefaults", "JSONDecoder", "JSONEncoder"])

        let violations = findTokenReferences(in: domainFiles, targets: forbidden)
        XCTAssertTrue(
            violations.isEmpty,
            "MochyCore/Domain must remain pure with zero networking/persistence/codec/transport/store refs:\n\(format(violations))"
        )
    }

    // MARK: - Rule 2: L1 Transport & Persistence Never Reference L2 Stores

    func testTransportAndPersistenceNeverReferenceStores() throws {
        let l1Files = swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Transport")
            + swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Persistence")
        let storeTypes = topLevelTypeNames(in: swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Stores"))

        let violations = findTokenReferences(in: l1Files, targets: storeTypes)
        XCTAssertTrue(
            violations.isEmpty,
            "MochyCore/Transport and Persistence must not reference MochyCore/Stores:\n\(format(violations))"
        )
    }

    // MARK: - Rule 3: L2 Stores Have Zero Sibling Store-to-Store Coupling

    func testDomainStoresHaveNoSiblingStoreReferences() throws {
        let storeFiles = swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Stores")
        var filesByStoreGroup: [String: [URL]] = [:]
        for file in storeFiles {
            let stem = file.deletingPathExtension().lastPathComponent
            let group = stem.split(separator: "+", maxSplits: 1).first.map(String.init) ?? stem
            filesByStoreGroup[group, default: []].append(file)
        }
        var typesByGroup: [String: Set<String>] = [:]
        for (group, files) in filesByStoreGroup {
            typesByGroup[group] = topLevelTypeNames(in: files)
        }

        var violations: [String] = []
        for (group, files) in filesByStoreGroup.sorted(by: { $0.key < $1.key }) {
            var forbidden = Set<String>()
            for (otherGroup, otherTypes) in typesByGroup where otherGroup != group && otherGroup != "AppSessionStore" {
                if group == "EnvironmentsStore" && otherGroup == "TerminalSessionController" {
                    continue
                }
                forbidden.formUnion(otherTypes)
            }
            violations.append(contentsOf: findTokenReferences(in: files, targets: forbidden))
        }
        XCTAssertTrue(
            violations.isEmpty,
            "Domain Stores must not reference sibling Stores directly (wire callbacks in AppContainer):\n\(format(violations))"
        )
    }

    // MARK: - Rule 4: L2 Stores Expose Zero Public Client Properties

    func testStoresExposeNoPublicClientProperties() throws {
        let storeFiles = swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Stores")
        let directDecl = try NSRegularExpression(
            pattern: #"\bpublic\s+(?:let|var)\s+[A-Za-z0-9_]*[Cc]lient\b"#
        )
        let publicExt = try NSRegularExpression(
            pattern: #"\bpublic\s+extension\s+[A-Za-z0-9_]+\s*\{"#
        )
        let exposedMemberClient = try NSRegularExpression(
            pattern: #"^\s*(?:public\s+)?(?:let|var)\s+[A-Za-z0-9_]*[Cc]lient\b"#,
            options: [.anchorsMatchLines]
        )

        var violations: [String] = []
        for file in storeFiles {
            let code = stripCommentsAndStrings(try String(contentsOf: file, encoding: .utf8))
            let ns = code as NSString
            let fullRange = NSRange(location: 0, length: ns.length)
            if directDecl.firstMatch(in: code, range: fullRange) != nil {
                violations.append("\(relativePath(file)): exposes public client property")
            }
            for match in publicExt.matches(in: code, range: fullRange) {
                let body = extractBraceBlock(in: code, openingBraceOffset: match.range.upperBound - 1)
                let bodyNS = body as NSString
                if exposedMemberClient.firstMatch(in: body, range: NSRange(location: 0, length: bodyNS.length)) != nil {
                    violations.append("\(relativePath(file)): exposes client property in public extension")
                }
            }
        }
        XCTAssertTrue(
            violations.isEmpty,
            "MochyCore/Stores must encapsulate Transport clients behind Store methods:\n\(format(violations))"
        )
    }

    private func extractBraceBlock(in source: String, openingBraceOffset: Int) -> String {
        let ns = source as NSString
        guard openingBraceOffset < ns.length else { return "" }
        let startIdx = source.index(source.startIndex, offsetBy: openingBraceOffset)
        var depth = 0
        var idx = startIdx
        var bodyStart: String.Index?
        while idx < source.endIndex {
            let ch = source[idx]
            if ch == "{" {
                depth += 1
                if depth == 1 {
                    bodyStart = source.index(after: idx)
                }
            } else if ch == "}" {
                depth -= 1
                if depth == 0, let bodyStart {
                    return String(source[bodyStart..<idx])
                }
            }
            idx = source.index(after: idx)
        }
        return ""
    }

    // MARK: - Rule 5: URLSession/URLRequest/WebSocket/HTTPHelper Confined to Transport (0 Exemptions)

    func testRawNetworkingConfinedToTransportLayer() throws {
        let allSources = swiftFiles(under: "Packages/MochyCore/Sources/MochyCore")
        let nonTransport = allSources.filter { file in
            let rel = relativePath(file)
            return !rel.hasPrefix("Packages/MochyCore/Sources/MochyCore/Transport/")
        }
        let violations = findTokenReferences(
            in: nonTransport,
            targets: ["URLSession", "URLRequest", "URLSessionWebSocketTask", "HTTPHelper"]
        )
        XCTAssertTrue(
            violations.isEmpty,
            "URLSession/URLRequest/URLSessionWebSocketTask/HTTPHelper may only appear in MochyCore/Transport:\n\(format(violations))"
        )
    }

    // MARK: - Rule 6: L3 DesignSystem Purity & UIKit Boundary

    func testDesignSystemIsolationAndCoreArtworkNoUIKit() throws {
        let coreAndArtwork = swiftFiles(under: "App/DesignSystem/Core")
            + swiftFiles(under: "App/DesignSystem/Artwork")
        var uiKitViolations: [String] = []
        for file in coreAndArtwork {
            let code = stripCommentsAndStrings(try String(contentsOf: file, encoding: .utf8))
            if containsWord("UIKit", in: code) || containsWord("UIApplication", in: code) {
                uiKitViolations.append("\(relativePath(file)): references UIKit/UIApplication")
            }
        }
        XCTAssertTrue(
            uiKitViolations.isEmpty,
            "DesignSystem/Core and DesignSystem/Artwork must stay platform-neutral:\n\(format(uiKitViolations))"
        )

        let designSystemFiles = swiftFiles(under: "App/DesignSystem")
        let sharedTypes = topLevelTypeNames(in: swiftFiles(under: "App/Shared"))
        let featureTypes = topLevelTypeNames(in: swiftFiles(under: "App/Features"))
        let storeTypes = topLevelTypeNames(in: swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Stores"))
        let forbidden = sharedTypes.union(featureTypes).union(storeTypes)

        let layerViolations = findTokenReferences(in: designSystemFiles, targets: forbidden)
        XCTAssertTrue(
            layerViolations.isEmpty,
            "App/DesignSystem must not depend on App/Shared, App/Features, or MochyCore/Stores:\n\(format(layerViolations))"
        )
    }

    // MARK: - Rule 7: L3 Shared Never References L4 Features

    func testSharedNeverReferencesFeatures() throws {
        let sharedFiles = swiftFiles(under: "App/Shared")
        let featureTypes = topLevelTypeNames(in: swiftFiles(under: "App/Features"))

        let violations = findTokenReferences(in: sharedFiles, targets: featureTypes)
        XCTAssertTrue(
            violations.isEmpty,
            "App/Shared must not reference types declared in App/Features:\n\(format(violations))"
        )
    }

    // MARK: - Rule 8: L4 Feature-to-Feature Isolation

    func testFeaturesHaveZeroCrossFeatureReferences() throws {
        let featuresRoot = iosRoot.appendingPathComponent("App/Features")
        let entries = try FileManager.default.contentsOfDirectory(
            at: featuresRoot,
            includingPropertiesForKeys: [.isDirectoryKey],
            options: [.skipsHiddenFiles]
        )
        let featureNames = entries
            .filter { (try? $0.resourceValues(forKeys: [.isDirectoryKey]).isDirectory) == true }
            .map(\.lastPathComponent)
            .sorted()

        var filesByFeature: [String: [URL]] = [:]
        var typesByFeature: [String: Set<String>] = [:]
        for name in featureNames {
            let files = swiftFiles(under: "App/Features/\(name)")
            filesByFeature[name] = files
            typesByFeature[name] = topLevelTypeNames(in: files)
        }

        var violations: [String] = []
        for source in featureNames {
            let sourceFiles = filesByFeature[source] ?? []
            for target in featureNames where target != source {
                let edge = "\(source)->\(target)"
                if Self.allowedFeatureEdges.contains(edge) { continue }
                let hits = findTokenReferences(in: sourceFiles, targets: typesByFeature[target] ?? [])
                for hit in hits {
                    violations.append("[\(edge)] \(hit)")
                }
            }
        }
        XCTAssertTrue(
            violations.isEmpty,
            "Cross-feature references are forbidden (promote shared code to App/Shared or MochyCore):\n\(format(violations))"
        )
    }

    // MARK: - Rule 9: Single-Implementation Protocol Ban

    func testEveryProtocolHasAtLeastTwoConformingTypes() throws {
        let prodFiles = swiftFiles(under: "Packages/MochyCore/Sources")
            + swiftFiles(under: "App")
            + swiftFiles(under: "LiveActivity")
            + swiftFiles(under: "ShareExtension")
        let allIOSFiles = prodFiles
            + swiftFiles(under: "Packages/MochyCore/Tests")
            + swiftFiles(under: "UITests")

        let protocolRegex = try NSRegularExpression(
            pattern: #"^\s*(?:(?:public|internal|package|private|fileprivate)\s+)*protocol\s+([A-Z][A-Za-z0-9_]*)\b"#,
            options: [.anchorsMatchLines]
        )
        let typeConformsRegex = try NSRegularExpression(
            pattern: #"\b(?:struct|class|enum|actor)\s+([A-Za-z_][A-Za-z0-9_]*)(?:\s*<[^>]*>)?\s*:\s*([^{]+)\{"#
        )
        let extConformsRegex = try NSRegularExpression(
            pattern: #"\bextension\s+([A-Za-z_][A-Za-z0-9_.]*)\s*:\s*([^{]+)\{"#
        )

        var protocols: [(name: String, file: String)] = []
        for file in prodFiles {
            let code = stripCommentsAndStrings(try String(contentsOf: file, encoding: .utf8))
            let ns = code as NSString
            let matches = protocolRegex.matches(in: code, range: NSRange(location: 0, length: ns.length))
            for m in matches {
                protocols.append((ns.substring(with: m.range(at: 1)), relativePath(file)))
            }
        }
        XCTAssertFalse(protocols.isEmpty, "Expected to discover at least one protocol in ios/")

        var conformersByProtocol: [String: Set<String>] = [:]
        for file in allIOSFiles {
            let code = stripCommentsAndStrings(try String(contentsOf: file, encoding: .utf8))
            let ns = code as NSString
            let fullRange = NSRange(location: 0, length: ns.length)

            for regex in [typeConformsRegex, extConformsRegex] {
                for m in regex.matches(in: code, range: fullRange) {
                    let typeName = ns.substring(with: m.range(at: 1))
                    let rawInheritance = ns.substring(with: m.range(at: 2))
                    let inheritance = rawInheritance.components(separatedBy: " where ").first ?? rawInheritance
                    for proto in protocols where containsWord(proto.name, in: inheritance) {
                        conformersByProtocol[proto.name, default: []].insert(typeName)
                    }
                }
            }
        }

        var violations: [String] = []
        for proto in protocols {
            let conformers = conformersByProtocol[proto.name] ?? []
            if conformers.count < 2 {
                violations.append(
                    "\(proto.file): protocol \(proto.name) has \(conformers.count) conformer(s): \(conformers.sorted())"
                )
            }
        }
        XCTAssertTrue(
            violations.isEmpty,
            "Every protocol in ios/ must have >= 2 conforming types (single-implementation ban):\n\(format(violations))"
        )
    }

    // MARK: - Rule 10: L2.1 Composition Root Services Hold Zero L4 Feature Types

    func testCompositionRootServicesHoldNoFeatureTypes() throws {
        let compositionFiles = [
            iosRoot.appendingPathComponent("App/AppContainer.swift"),
            iosRoot.appendingPathComponent("App/AppContainer+Stores.swift"),
            iosRoot.appendingPathComponent("App/AppDelegate.swift"),
        ]
        let featureTypes = topLevelTypeNames(in: swiftFiles(under: "App/Features"))
        let violations = findTokenReferences(in: compositionFiles, targets: featureTypes)
        XCTAssertTrue(
            violations.isEmpty,
            "Composition root services must not reference types declared in App/Features:\n\(format(violations))"
        )
    }

    // MARK: - Rule 11: Non-Root App Layers Never Reference Composition Root

    func testNonRootAppLayersNeverReferenceCompositionRoot() throws {
        let nonRootFiles = swiftFiles(under: "App/DesignSystem")
            + swiftFiles(under: "App/Shared")
            + swiftFiles(under: "App/Features")
            + swiftFiles(under: "App/Intents")
            + swiftFiles(under: "ShareExtension")
        let compositionTypes: Set<String> = [
            "AppContainer",
            "AppDelegate",
            "MochyAppDelegate",
            "MochyApp",
            "MainTabView",
        ]
        let violations = findTokenReferences(in: nonRootFiles, targets: compositionTypes)
        XCTAssertTrue(
            violations.isEmpty,
            "App/DesignSystem, App/Shared, App/Features, App/Intents, and ShareExtension must not reference composition root types (inject focused stores/services via @Environment):\n\(format(violations))"
        )
    }

    // MARK: - Rule 12: Non-Root App Layers Never Reference L1 Transport or Persistence

    func testNonRootAppLayersNeverReferenceTransportOrPersistence() throws {
        let nonRootFiles = swiftFiles(under: "App/DesignSystem")
            + swiftFiles(under: "App/Shared")
            + swiftFiles(under: "App/Features")
            + swiftFiles(under: "App/Intents")
            + swiftFiles(under: "ShareExtension")
            + swiftFiles(under: "LiveActivity")
        let l1Types = topLevelTypeNames(in: swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Transport"))
            .union(topLevelTypeNames(in: swiftFiles(under: "Packages/MochyCore/Sources/MochyCore/Persistence")))
        let violations = findTokenReferences(in: nonRootFiles, targets: l1Types)
        XCTAssertTrue(
            violations.isEmpty,
            "App/DesignSystem, App/Shared, App/Features, App/Intents, ShareExtension, and LiveActivity must access networking/persistence through L2 Stores rather than L1 Transport/Persistence types:\n\(format(violations))"
        )
    }

    // MARK: - Rule 13: App/Intents & ShareExtension Isolation

    func testIntentsAndShareExtensionIsolation() throws {
        let featureTypes = topLevelTypeNames(in: swiftFiles(under: "App/Features"))
        let sharedTypes = topLevelTypeNames(in: swiftFiles(under: "App/Shared"))

        let intentViolations = findTokenReferences(
            in: swiftFiles(under: "App/Intents"),
            targets: featureTypes
        )
        XCTAssertTrue(
            intentViolations.isEmpty,
            "App/Intents must not reference types declared in App/Features:\n\(format(intentViolations))"
        )

        let shareExtensionViolations = findTokenReferences(
            in: swiftFiles(under: "ShareExtension"),
            targets: featureTypes.union(sharedTypes)
        )
        XCTAssertTrue(
            shareExtensionViolations.isEmpty,
            "ShareExtension must not reference types declared in App/Features or App/Shared (use DesignSystem/{Core,Artwork} and MochyCore L0/L2):\n\(format(shareExtensionViolations))"
        )
    }

    // MARK: - Scanner Helpers

    private func swiftFiles(under relativeDir: String) -> [URL] {
        let dir = iosRoot.appendingPathComponent(relativeDir)
        guard FileManager.default.fileExists(atPath: dir.path),
              let enumerator = FileManager.default.enumerator(
                at: dir,
                includingPropertiesForKeys: [.isRegularFileKey],
                options: [.skipsHiddenFiles]
              ) else {
            return []
        }
        var results: [URL] = []
        for case let url as URL in enumerator {
            if url.pathComponents.contains(".build") {
                enumerator.skipDescendants()
                continue
            }
            if url.pathExtension == "swift" {
                results.append(url)
            }
        }
        return results.sorted { $0.path < $1.path }
    }

    private func topLevelTypeNames(in files: [URL]) -> Set<String> {
        let regex = try! NSRegularExpression(
            pattern: #"^(?:(?:public|internal|package|open|final|indirect|nonisolated)\s+)*(?:struct|class|enum|actor|protocol)\s+([A-Z][A-Za-z0-9_]*)\b"#,
            options: [.anchorsMatchLines]
        )
        var names = Set<String>()
        for file in files {
            guard let raw = try? String(contentsOf: file, encoding: .utf8) else { continue }
            let code = stripCommentsAndStrings(raw)
            let ns = code as NSString
            for match in regex.matches(in: code, range: NSRange(location: 0, length: ns.length)) {
                names.insert(ns.substring(with: match.range(at: 1)))
            }
        }
        return names
    }

    private func findTokenReferences(in files: [URL], targets: Set<String>) -> [String] {
        guard !targets.isEmpty else { return [] }
        var violations: [String] = []
        for file in files {
            guard let raw = try? String(contentsOf: file, encoding: .utf8) else { continue }
            let tokens = identifierTokens(in: stripCommentsAndStrings(raw))
            let hits = tokens.intersection(targets).sorted()
            if !hits.isEmpty {
                violations.append("\(relativePath(file)) -> \(hits.joined(separator: ", "))")
            }
        }
        return violations
    }

    private func containsWord(_ word: String, in text: String) -> Bool {
        identifierTokens(in: text).contains(word)
    }

    private func identifierTokens(in text: String) -> Set<String> {
        var tokens = Set<String>()
        var current = ""
        for scalar in text.unicodeScalars {
            let v = scalar.value
            let isIdent = (v >= 65 && v <= 90) || (v >= 97 && v <= 122) || (v >= 48 && v <= 57) || v == 95
            if isIdent {
                current.unicodeScalars.append(scalar)
            } else if !current.isEmpty {
                tokens.insert(current)
                current.removeAll(keepingCapacity: true)
            }
        }
        if !current.isEmpty {
            tokens.insert(current)
        }
        return tokens
    }

    private func stripCommentsAndStrings(_ source: String) -> String {
        var out = String()
        out.reserveCapacity(source.count)
        let chars = Array(source)
        let count = chars.count
        var i = 0
        while i < count {
            if chars[i] == "/" && i + 1 < count && chars[i + 1] == "/" {
                while i < count && chars[i] != "\n" { i += 1 }
                continue
            }
            if chars[i] == "/" && i + 1 < count && chars[i + 1] == "*" {
                i += 2
                var depth = 1
                while i < count && depth > 0 {
                    if chars[i] == "/" && i + 1 < count && chars[i + 1] == "*" {
                        depth += 1; i += 2
                    } else if chars[i] == "*" && i + 1 < count && chars[i + 1] == "/" {
                        depth -= 1; i += 2
                    } else {
                        if chars[i] == "\n" { out.append("\n") }
                        i += 1
                    }
                }
                continue
            }
            if chars[i] == "\"" {
                i += 1
                out.append(" ")
                while i < count && chars[i] != "\"" {
                    if chars[i] == "\\" && i + 1 < count {
                        i += 2
                        continue
                    }
                    if chars[i] == "\n" { out.append("\n") }
                    i += 1
                }
                if i < count { i += 1 }
                continue
            }
            out.append(chars[i])
            i += 1
        }
        return out
    }

    private func relativePath(_ url: URL) -> String {
        let prefix = iosRoot.path.hasSuffix("/") ? iosRoot.path : iosRoot.path + "/"
        if url.path.hasPrefix(prefix) {
            return String(url.path.dropFirst(prefix.count))
        }
        return url.lastPathComponent
    }

    private func format(_ items: [String]) -> String {
        items.map { "  - \($0)" }.joined(separator: "\n")
    }
}
