import DisplayCore
import SwiftUI

struct CreateDisplaySheet: View {
    @ObservedObject var model: Dashboard
    @Environment(\.dismiss) private var dismiss

    @State private var name = ""
    @State private var choice: ResolutionChoice = .preset(PixelSize(width: 1920, height: 1080))
    @State private var customWidth = "1920"
    @State private var customHeight = "1080"
    @State private var lease: LeaseOption = .none
    @State private var failure: String?
    @State private var hoveredPreset: PixelSize?
    @State private var hoveringCustom = false

    private enum ResolutionChoice: Hashable {
        case preset(PixelSize)
        case custom
    }

    private enum LeaseOption: Hashable {
        case none
        case minutes30
        case hour1
        case hours4

        var seconds: Int? {
            switch self {
            case .none: return nil
            case .minutes30: return 1800
            case .hour1: return 3600
            case .hours4: return 14400
            }
        }
    }

    private struct ResolutionPreset: Identifiable {
        let size: PixelSize
        let subtitle: String
        var id: PixelSize { size }
    }

    private var presets: [ResolutionPreset] {
        [
            ResolutionPreset(size: PixelSize(width: 1280, height: 720), subtitle: ui("HD · 16:9")),
            ResolutionPreset(size: PixelSize(width: 1920, height: 1080), subtitle: ui("Full HD · 16:9")),
            ResolutionPreset(size: PixelSize(width: 2560, height: 1440), subtitle: ui("QHD · 16:9")),
            ResolutionPreset(size: PixelSize(width: 1080, height: 1920), subtitle: ui("Portrait · 9:16")),
        ]
    }

    private var namePlaceholder: String {
        let taken = Set((model.sessions ?? []).map { $0.name.lowercased() })
        if let suggested = (1...DisplayRegistry.maximumDisplays)
            .map({ "AgentScreen \($0)" })
            .first(where: { !taken.contains($0.lowercased()) }) {
            return uiFormat("Optional (e.g. %@)", suggested)
        }
        return ui("Optional")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            VStack(alignment: .leading, spacing: 4) {
                Text(ui("New display"))
                    .font(.system(size: 19, weight: .semibold))
                Text(ui("Opens live in AgentScreen immediately after creation."))
                    .font(.system(size: 12))
                    .foregroundStyle(Palette.dim)
            }

            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Name"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Palette.dim)
                TextField(namePlaceholder, text: $name)
                    .textFieldStyle(.roundedBorder)
            }

            VStack(alignment: .leading, spacing: 8) {
                Text(ui("Resolution"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Palette.dim)

                LazyVGrid(
                    columns: [GridItem(.flexible(), spacing: 8), GridItem(.flexible(), spacing: 8)],
                    spacing: 8
                ) {
                    ForEach(presets) { preset in
                        presetCard(preset)
                    }
                }

                customResolutionButton

                if choice == .custom {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 8) {
                            TextField(ui("Width"), text: $customWidth)
                                .textFieldStyle(.roundedBorder)
                                .accessibilityLabel(ui("Width"))
                            Text(verbatim: "×")
                                .foregroundStyle(Palette.dim)
                            TextField(ui("Height"), text: $customHeight)
                                .textFieldStyle(.roundedBorder)
                                .accessibilityLabel(ui("Height"))
                            Button {
                                swap(&customWidth, &customHeight)
                            } label: {
                                Image(systemName: "arrow.left.arrow.right")
                                    .font(.system(size: 11, weight: .medium))
                            }
                            .buttonStyle(OutlineButton())
                            .help(ui("Swap width and height"))
                            .accessibilityLabel(ui("Swap width and height"))
                        }
                        Text(ui("640–3840 px per side, up to 8.3M pixels"))
                            .font(.system(size: 11))
                            .foregroundStyle(Palette.dim)
                    }
                    .padding(.top, 2)
                }
            }

            VStack(alignment: .leading, spacing: 6) {
                Text(ui("Duration"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Palette.dim)
                Picker(ui("Duration"), selection: $lease) {
                    Text(ui("No limit")).tag(LeaseOption.none)
                    Text(ui("30m")).tag(LeaseOption.minutes30)
                    Text(ui("1h")).tag(LeaseOption.hour1)
                    Text(ui("4h")).tag(LeaseOption.hours4)
                }
                .labelsHidden()
                .pickerStyle(.segmented)
            }

            if let failure {
                Text(failure)
                    .font(.system(size: 12))
                    .foregroundStyle(Palette.warning)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack(spacing: 10) {
                Spacer()
                if model.creating {
                    ProgressView().controlSize(.small)
                }
                Button(ui("Cancel"), role: .cancel) {
                    dismiss()
                }
                .buttonStyle(OutlineButton())
                Button(ui("Create")) {
                    create()
                }
                .buttonStyle(FilledButton())
                .keyboardShortcut(.defaultAction)
            }
            .padding(.top, 2)
        }
        .disabled(model.creating)
        .interactiveDismissDisabled(model.creating)
        .padding(22)
        .frame(width: 420)
        .background(Palette.panel)
        .foregroundStyle(Palette.text)
        .tint(Palette.mint)
    }

    private func presetCard(_ preset: ResolutionPreset) -> some View {
        let selected = (choice == .preset(preset.size))
        let hovered = (hoveredPreset == preset.size)
        let aspect = CGFloat(preset.size.aspectRatio)
        let iconW: CGFloat = preset.size.isPortrait ? max(10, 18 * aspect) : 22
        let iconH: CGFloat = preset.size.isPortrait ? 18 : max(10, 22 / aspect)

        return Button {
            choice = .preset(preset.size)
            failure = nil
        } label: {
            HStack(spacing: 10) {
                ZStack {
                    RoundedRectangle(cornerRadius: 2.5)
                        .strokeBorder(selected ? Palette.mint : Palette.dim.opacity(0.65), lineWidth: 1.4)
                        .frame(width: iconW, height: iconH)
                }
                .frame(width: 24, height: 20)
                .accessibilityHidden(true)

                VStack(alignment: .leading, spacing: 2) {
                    Text(preset.size.label)
                        .font(.system(size: 12, weight: .semibold, design: .monospaced))
                        .foregroundStyle(Palette.text)
                    Text(preset.subtitle)
                        .font(.system(size: 10))
                        .foregroundStyle(Palette.dim)
                }

                Spacer(minLength: 0)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .background(
                RoundedRectangle(cornerRadius: 8)
                    .fill(selected ? Palette.elevated : (hovered ? Palette.elevated.opacity(0.65) : Palette.stage))
            )
            .overlay(
                RoundedRectangle(cornerRadius: 8)
                    .strokeBorder(
                        selected ? Palette.mint : (hovered ? Palette.dim.opacity(0.55) : Palette.line),
                        lineWidth: selected ? 1.5 : 1
                    )
            )
            .contentShape(RoundedRectangle(cornerRadius: 8))
        }
        .buttonStyle(.plain)
        .onHover { isHovering in
            hoveredPreset = isHovering ? preset.size : (hoveredPreset == preset.size ? nil : hoveredPreset)
        }
    }

    private var customResolutionButton: some View {
        let selected = (choice == .custom)
        return Button {
            choice = .custom
            failure = nil
        } label: {
            HStack(spacing: 8) {
                Image(systemName: "rectangle.dashed")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(selected ? Palette.mint : Palette.dim)
                Text(ui("Custom resolution"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(Palette.text)
                Spacer()
                if selected {
                    Image(systemName: "checkmark")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(Palette.mint)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .background(
                RoundedRectangle(cornerRadius: 8)
                    .fill(selected ? Palette.elevated : (hoveringCustom ? Palette.elevated.opacity(0.65) : Palette.stage))
            )
            .overlay(
                RoundedRectangle(cornerRadius: 8)
                    .strokeBorder(
                        selected ? Palette.mint : (hoveringCustom ? Palette.dim.opacity(0.55) : Palette.line),
                        lineWidth: selected ? 1.5 : 1
                    )
            )
            .contentShape(RoundedRectangle(cornerRadius: 8))
        }
        .buttonStyle(.plain)
        .onHover { isHovering in
            hoveringCustom = isHovering
        }
    }

    private func resolvedSize() throws -> PixelSize {
        switch choice {
        case .preset(let size):
            return size
        case .custom:
            let wText = customWidth.trimmingCharacters(in: .whitespacesAndNewlines)
            let hText = customHeight.trimmingCharacters(in: .whitespacesAndNewlines)
            guard let width = Int(wText), let height = Int(hText) else {
                throw DisplayFailure(.invalidInput, ui("Enter numeric width and height values."))
            }
            let size = PixelSize(width: width, height: height)
            try size.validate()
            return size
        }
    }

    private func create() {
        failure = nil
        Task { @MainActor in
            do {
                let size = try resolvedSize()
                _ = try await model.create(name: name, size: size, ttl: lease.seconds)
                dismiss()
            } catch {
                failure = error.localizedDescription
            }
        }
    }
}
