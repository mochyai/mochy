import MochyCore
import SwiftUI
import UIKit

/// Authenticated user avatar fetching `/api/user/{sub}/avatar?v={version}` with initials fallback.
struct AuthenticatedAvatarView: View {
    let session: AppSessionStore
    let avatarURL: URL?
    let initials: String
    let diameter: CGFloat

    @Environment(\.mochyTokens) private var tokens
    @State private var loadedImage: UIImage?

    var body: some View {
        Group {
            if let loadedImage {
                Image(uiImage: loadedImage)
                    .resizable()
                    .scaledToFill()
                    .frame(width: diameter, height: diameter)
                    .clipShape(Circle())
                    .overlay {
                        Circle().strokeBorder(tokens.edge, lineWidth: 0.5)
                    }
            } else {
                Circle()
                    .fill(tokens.accentFill1)
                    .frame(width: diameter, height: diameter)
                    .overlay {
                        Text(initials.isEmpty ? "M" : initials)
                            .font(MochyFont.custom(size: diameter * 0.4, weight: .semibold))
                            .foregroundStyle(tokens.accentInk)
                    }
            }
        }
        .task(id: avatarURL?.absoluteString) {
            await loadAvatar()
        }
    }

    private func loadAvatar() async {
        guard let url = avatarURL else {
            loadedImage = nil
            return
        }
        do {
            let (data, response) = try await session.fetchMediaData(
                from: url,
                requiresAuth: true
            )
            guard let http = response as? HTTPURLResponse,
                  (200..<300).contains(http.statusCode),
                  let image = UIImage(data: data) else {
                loadedImage = nil
                return
            }
            loadedImage = image
        } catch {
            loadedImage = nil
        }
    }
}
