import DisplayCore
import SwiftUI

struct CreateDisplaySheet: View {
    @ObservedObject var model: Dashboard
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var preset = "1920x1080"
    @State private var customSize = ""
    @State private var failure: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text(ui("New display")).font(.system(size: 20, weight: .semibold))
            VStack(alignment: .leading, spacing: 7) {
                Text(ui("Name")).foregroundStyle(Palette.dim)
                TextField(ui("Optional"), text: $name)
                    .textFieldStyle(.roundedBorder)
            }
            Picker(ui("Resolution"), selection: $preset) {
                Text("1280 × 720").tag("1280x720")
                Text("1920 × 1080").tag("1920x1080")
                Text("2560 × 1440").tag("2560x1440")
                Text(ui("1080 × 1920 (portrait)")).tag("1080x1920")
                Text(ui("Custom…")).tag("custom")
            }
            if preset == "custom" {
                TextField("1920x1080", text: $customSize, prompt: Text("1920x1080"))
                    .textFieldStyle(.roundedBorder)
                    .accessibilityLabel(ui("Custom resolution"))
            }
            if let failure {
                Text(failure).foregroundStyle(Palette.warning).fixedSize(horizontal: false, vertical: true)
            }
            HStack(spacing: 12) {
                Spacer()
                if model.creating { ProgressView().controlSize(.small) }
                Button(ui("Cancel"), role: .cancel) { dismiss() }
                Button(ui("Create")) { create() }.buttonStyle(FilledButton()).keyboardShortcut(.defaultAction)
            }
        }
        .disabled(model.creating)
        .interactiveDismissDisabled(model.creating)
        .padding(24)
        .frame(width: 365)
        .background(Palette.panel)
        .foregroundStyle(Palette.text)
    }

    private func create() {
        Task {
            do {
                let size = try PixelSize(parsing: preset == "custom" ? customSize : preset)
                try await model.create(name: name, size: size)
                dismiss()
            } catch {
                failure = error.localizedDescription
            }
        }
    }
}
