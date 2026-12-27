import ActivityKit
import Foundation
import MochyCore

/// Shared ActivityKit attributes compiled into both `Mochy` and `MochyLiveActivity`,
/// reusing `MochyCore.MochyRunActivityState` as its `ContentState`.
public struct MochyRunActivityAttributes: ActivityAttributes, Sendable {
    public typealias ContentState = MochyRunActivityState

    public var branchId: String
    public var title: String

    public init(branchId: String, title: String) {
        self.branchId = branchId
        self.title = title
    }
}
