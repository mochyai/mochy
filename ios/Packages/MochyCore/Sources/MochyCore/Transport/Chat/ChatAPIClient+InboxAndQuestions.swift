import Foundation

extension ChatAPIClient {
    // MARK: - Inbox & Questions

    func setInboxDelivery(itemId: String, deliver: String) async throws {
        struct DeliveryBody: Encodable { let deliver: String }
        let body = try JSONEncoder().encode(DeliveryBody(deliver: deliver))
        let req = try session.authorizedRequest(path: "/api/inbox/\(itemId)/delivery", method: "PATCH", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    func withdrawInboxItem(itemId: String) async throws {
        let req = try session.authorizedRequest(path: "/api/inbox/\(itemId)", method: "DELETE")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    func answerQuestion(id: String, answers: QuestionAnswerPayload) async throws {
        let body = try MochyJSON.makeEncoder().encode(answers)
        let req = try session.authorizedRequest(path: "/api/questions/\(id)/answer", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    func sendQuestionPresence(questionId: String, clientId: String, watching: Bool, seq: Int64) async {
        struct PresenceBody: Encodable {
            let client: String
            let watching: Bool
            let engaged: Bool
            let seq: Int64
        }
        do {
            let body = try JSONEncoder().encode(
                PresenceBody(client: clientId, watching: watching, engaged: false, seq: seq)
            )
            let req = try session.authorizedRequest(
                path: "/api/questions/\(questionId)/presence",
                method: "POST",
                body: body
            )
            let (_, http) = try await HTTPHelper.perform(session: session.urlSession, request: req)
            if !(200..<300).contains(http.statusCode) {
                Self.logger.debug("Best-effort question presence returned HTTP \(http.statusCode)")
            }
        } catch {
            Self.logger.debug("Best-effort question presence failed for \(questionId): \(error.localizedDescription)")
        }
    }
}
