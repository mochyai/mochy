import Foundation

extension ChatAPIClient {
    // MARK: - Admissions & Run Controls

    func admitNewTree(
        key: String,
        clientId: String,
        message: MessagePayload,
        agent: RunOverrides?,
        environment: InitialBranchEnvironmentRequest? = nil,
        envPolicy: String? = nil,
        lockEnv: Bool? = nil
    ) async throws -> AdmitResponse {
        struct Body: Encodable {
            let key: String
            let message: MessagePayload
            let clientId: String
            let agent: RunOverrides?
            let environment: InitialBranchEnvironmentRequest?
            let envPolicy: String?
            let lockEnv: Bool?
            private enum CodingKeys: String, CodingKey {
                case key, message, agent, environment
                case clientId = "client_id"
                case envPolicy = "env_policy"
                case lockEnv = "lock_env"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(
            Body(
                key: key,
                message: message,
                clientId: clientId,
                agent: agent,
                environment: environment,
                envPolicy: envPolicy,
                lockEnv: lockEnv
            )
        )
        let req = try session.authorizedRequest(path: "/api/trees", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func sendToBranch(
        branchId: String,
        key: String,
        clientId: String,
        message: MessagePayload,
        agent: RunOverrides?,
        queue: Bool
    ) async throws -> AdmitResponse {
        struct Body: Encodable {
            let key: String
            let message: MessagePayload
            let clientId: String
            let agent: RunOverrides?
            let queue: Bool?
            private enum CodingKeys: String, CodingKey {
                case key, message, agent, queue
                case clientId = "client_id"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(
            Body(key: key, message: message, clientId: clientId, agent: agent, queue: queue ? true : nil)
        )
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/messages", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func cancelBranch(branchId: String) async throws {
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/cancel", method: "POST")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    func stopRunByKey(key: String) async throws {
        struct StopBody: Encodable { let key: String }
        let body = try JSONEncoder().encode(StopBody(key: key))
        let req = try session.authorizedRequest(path: "/api/runs/stop", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    func continueBranch(branchId: String, key: String, agent: RunOverrides?) async throws -> AdmitResponse {
        struct ContinueBody: Encodable {
            let key: String
            let agent: RunOverrides?
        }
        let body = try MochyJSON.makeEncoder().encode(ContinueBody(key: key, agent: agent))
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/continue", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func regenerateBranch(
        branchId: String,
        treeId: String?,
        atNo: Int64?,
        key: String,
        agent: RunOverrides?
    ) async throws -> AdmitResponse {
        struct RegenBody: Encodable {
            let key: String
            let tree: String?
            let atNo: Int64?
            let agent: RunOverrides?
            private enum CodingKeys: String, CodingKey {
                case key, tree, agent
                case atNo = "at_no"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(
            RegenBody(key: key, tree: treeId, atNo: atNo, agent: agent)
        )
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/regenerate", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func forkTree(
        treeId: String,
        parentNodeId: String?,
        fromRoot: Bool = false,
        key: String,
        message: MessagePayload,
        agent: RunOverrides?
    ) async throws -> AdmitResponse {
        struct ForkBody: Encodable {
            let key: String
            let message: MessagePayload
            let from: String?
            let fromRoot: Bool?
            let agent: RunOverrides?

            private enum CodingKeys: String, CodingKey {
                case key, message, from, agent
                case fromRoot = "from_root"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(
            ForkBody(
                key: key,
                message: message,
                from: fromRoot ? nil : parentNodeId,
                fromRoot: fromRoot ? true : nil,
                agent: agent
            )
        )
        let req = try session.authorizedRequest(path: "/api/trees/\(treeId)/fork", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func compactBranch(
        branchId: String,
        key: String,
        agent: RunOverrides? = nil
    ) async throws -> AdmitResponse {
        struct CompactBody: Encodable {
            let key: String
            let agent: RunOverrides?
        }
        let encodedBranch = HTTPHelper.encodePathSegment(branchId)
        let body = try MochyJSON.makeEncoder().encode(CompactBody(key: key, agent: agent))
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encodedBranch)/compact",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }
}
