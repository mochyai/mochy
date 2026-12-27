import Foundation
import MochyCore
import os
import PhotosUI
import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// Native Camera capture sheet (`UIImagePickerController` `.camera`, `T-40` `IOS-NATIVE-R2`).
struct CameraPickerView: UIViewControllerRepresentable {
    let onPicked: (Data, String, String) -> Void
    let onCancel: () -> Void

    static var isCameraAvailable: Bool {
        UIImagePickerController.isSourceTypeAvailable(.camera)
    }

    func makeCoordinator() -> Coordinator {
        Coordinator(onPicked: onPicked, onCancel: onCancel)
    }

    func makeUIViewController(context: Context) -> UIImagePickerController {
        let picker = UIImagePickerController()
        picker.sourceType = .camera
        picker.mediaTypes = [UTType.image.identifier]
        picker.delegate = context.coordinator
        return picker
    }

    func updateUIViewController(_ uiViewController: UIImagePickerController, context: Context) {}

    final class Coordinator: NSObject, UINavigationControllerDelegate, UIImagePickerControllerDelegate {
        let onPicked: (Data, String, String) -> Void
        let onCancel: () -> Void

        init(onPicked: @escaping (Data, String, String) -> Void, onCancel: @escaping () -> Void) {
            self.onPicked = onPicked
            self.onCancel = onCancel
        }

        func imagePickerController(
            _ picker: UIImagePickerController,
            didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]
        ) {
            if let image = info[.originalImage] as? UIImage,
               let jpeg = image.jpegData(compressionQuality: 0.9) {
                onPicked(jpeg, "camera.jpg", "image/jpeg")
            } else {
                onCancel()
            }
        }

        func imagePickerControllerDidCancel(_ picker: UIImagePickerController) {
            onCancel()
        }
    }
}

/// Native Document Picker (`UIDocumentPickerViewController`) that caps picked URLs to remaining
/// slots, reads file `Data` off the main thread, and surfaces read failures to the caller.
struct NativeDocumentPickerView: UIViewControllerRepresentable {
    let allowedTypes: [UTType]
    let maxSelectionCount: Int
    let onPicked: @MainActor @Sendable ([ComposerDocumentPayload], String?) -> Void
    let onCancel: @MainActor @Sendable (String?) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(
            maxSelectionCount: maxSelectionCount,
            onPicked: onPicked,
            onCancel: onCancel
        )
    }

    func makeUIViewController(context: Context) -> UIDocumentPickerViewController {
        let controller = UIDocumentPickerViewController(forOpeningContentTypes: allowedTypes, asCopy: true)
        controller.allowsMultipleSelection = maxSelectionCount > 1
        controller.delegate = context.coordinator
        return controller
    }

    func updateUIViewController(_ uiViewController: UIDocumentPickerViewController, context: Context) {
        context.coordinator.maxSelectionCount = maxSelectionCount
    }

    final class Coordinator: NSObject, UIDocumentPickerDelegate {
        nonisolated private static let logger = Logger(subsystem: "ai.mochy.ios", category: "NativeDocumentPicker")
        var maxSelectionCount: Int
        let onPicked: @MainActor @Sendable ([ComposerDocumentPayload], String?) -> Void
        let onCancel: @MainActor @Sendable (String?) -> Void

        init(
            maxSelectionCount: Int,
            onPicked: @escaping @MainActor @Sendable ([ComposerDocumentPayload], String?) -> Void,
            onCancel: @escaping @MainActor @Sendable (String?) -> Void
        ) {
            self.maxSelectionCount = maxSelectionCount
            self.onPicked = onPicked
            self.onCancel = onCancel
        }

        func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) {
            let cap = max(0, maxSelectionCount)
            guard cap > 0, !urls.isEmpty else {
                onCancel(nil)
                return
            }
            let cappedURLs = Array(urls.prefix(cap))
            let onPicked = self.onPicked
            let onCancel = self.onCancel
            Task.detached(priority: .userInitiated) {
                var results: [ComposerDocumentPayload] = []
                var failedNames: [String] = []
                for url in cappedURLs {
                    let accessed = url.startAccessingSecurityScopedResource()
                    defer { if accessed { url.stopAccessingSecurityScopedResource() } }
                    let filename = url.lastPathComponent.isEmpty ? "file" : url.lastPathComponent
                    do {
                        let data = try Data(contentsOf: url)
                        let utType = UTType(filenameExtension: url.pathExtension)
                        let mime = utType?.preferredMIMEType ?? "application/octet-stream"
                        results.append(
                            ComposerDocumentPayload(
                                data: data,
                                filename: filename,
                                mimeType: mime,
                                utTypeIdentifier: utType?.identifier
                            )
                        )
                    } catch {
                        Self.logger.error("Failed to read picked document \(filename): \(error.localizedDescription)")
                        failedNames.append(filename)
                    }
                }
                let errorMessage: String?
                if failedNames.isEmpty {
                    errorMessage = nil
                } else if failedNames.count == 1 {
                    errorMessage = "无法读取文件「\(failedNames[0])」"
                } else {
                    errorMessage = "有 \(failedNames.count) 个文件读取失败"
                }
                await MainActor.run {
                    if results.isEmpty {
                        onCancel(errorMessage)
                    } else {
                        onPicked(results, errorMessage)
                    }
                }
            }
        }

        func documentPickerWasCancelled(_ controller: UIDocumentPickerViewController) {
            onCancel(nil)
        }
    }
}

/// ViewModifier presenting native PhotosPicker, Camera capture, and DocumentPicker sheets.
struct ComposerAttachmentPickersModifier: ViewModifier {
    @Binding var showingPhotosPicker: Bool
    @Binding var showingCameraPicker: Bool
    @Binding var showingDocumentPicker: Bool
    @Binding var pickerItems: [PhotosPickerItem]
    let remainingSlots: Int
    let allowAnyFile: Bool
    let onPickedPhotos: ([PhotosPickerItem]) -> Void
    let onPickedCamera: (Data, String, String) -> Void
    let onPickedDocuments: ([ComposerDocumentPayload], String?) -> Void
    let onDocumentReadError: (String) -> Void

    func body(content: Content) -> some View {
        content
            .onChange(of: pickerItems) { _, newItems in
                guard !newItems.isEmpty else { return }
                let picked = newItems
                pickerItems = []
                onPickedPhotos(picked)
            }
            .photosPicker(
                isPresented: $showingPhotosPicker,
                selection: $pickerItems,
                maxSelectionCount: max(1, remainingSlots),
                matching: .images
            )
            .fullScreenCover(isPresented: $showingCameraPicker) {
                CameraPickerView(
                    onPicked: { data, filename, mime in
                        showingCameraPicker = false
                        onPickedCamera(data, filename, mime)
                    },
                    onCancel: { showingCameraPicker = false }
                )
                .ignoresSafeArea()
            }
            .sheet(isPresented: $showingDocumentPicker) {
                NativeDocumentPickerView(
                    allowedTypes: allowAnyFile ? [.item] : [.png, .jpeg, .webP, .gif],
                    maxSelectionCount: max(1, remainingSlots),
                    onPicked: { files, readError in
                        showingDocumentPicker = false
                        onPickedDocuments(files, readError)
                    },
                    onCancel: { readError in
                        showingDocumentPicker = false
                        if let readError {
                            onDocumentReadError(readError)
                        }
                    }
                )
            }
    }
}
