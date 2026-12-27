import Foundation

public enum APNsEnvironment: String, Codable, Equatable, Sendable {
    case sandbox
    case production
}

@MainActor
public final class PushRegistrationClient {
    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    public func registerDevice(
        deviceID: String,
        deviceTokenHex: String,
        environment: APNsEnvironment = .production
    ) async throws {
        struct Payload: Encodable {
            let platform: String
            let environment: String
            let deviceToken: String

            private enum CodingKeys: String, CodingKey {
                case platform
                case environment
                case deviceToken = "device_token"
            }
        }

        let escapedID = HTTPHelper.encodePathSegment(deviceID)
        let body = try MochyJSON.makeEncoder().encode(
            Payload(
                platform: "ios",
                environment: environment.rawValue,
                deviceToken: deviceTokenHex.lowercased()
            )
        )
        let request = try session.authorizedRequest(
            path: "/api/push/devices/\(escapedID)",
            method: "PUT",
            body: body
        )
        let (data, response) = try await HTTPHelper.perform(session: session.urlSession, request: request)
        try HTTPHelper.validate(data: data, response: response)
    }

    public func unregisterDevice(deviceID: String) async throws {
        let escapedID = HTTPHelper.encodePathSegment(deviceID)
        let request = try session.authorizedRequest(
            path: "/api/push/devices/\(escapedID)",
            method: "DELETE"
        )
        let (data, response) = try await HTTPHelper.perform(session: session.urlSession, request: request)
        try HTTPHelper.validate(data: data, response: response)
    }

    public func registerLiveActivityToken(
        branchID: String,
        deviceID: String,
        activityTokenHex: String,
        environment: APNsEnvironment = .production
    ) async throws {
        struct Payload: Encodable {
            let deviceID: String
            let environment: String
            let activityToken: String

            private enum CodingKeys: String, CodingKey {
                case deviceID = "device_id"
                case environment
                case activityToken = "activity_token"
            }
        }

        let escapedBranch = HTTPHelper.encodePathSegment(branchID)
        let body = try MochyJSON.makeEncoder().encode(
            Payload(
                deviceID: deviceID,
                environment: environment.rawValue,
                activityToken: activityTokenHex.lowercased()
            )
        )
        let request = try session.authorizedRequest(
            path: "/api/push/branches/\(escapedBranch)/live-activity",
            method: "PUT",
            body: body
        )
        let (data, response) = try await HTTPHelper.perform(session: session.urlSession, request: request)
        try HTTPHelper.validate(data: data, response: response)
    }
}
