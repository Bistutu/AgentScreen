import Foundation
import SwiftUI

/// Explicit language override supporting deterministic bilingual EN & zh-Hans
/// rendering inside unit tests and offscreen snapshot harnesses.
public enum AgentScreenLanguage: String, CaseIterable, Sendable {
    case system
    case en
    case zhHans = "zh-Hans"

    public var lprojCode: String? {
        switch self {
        case .system: return nil
        case .en: return "en"
        case .zhHans: return "zh-Hans"
        }
    }

    public var locale: Locale {
        switch self {
        case .system: return .autoupdatingCurrent
        case .en: return Locale(identifier: "en")
        case .zhHans: return Locale(identifier: "zh-Hans")
        }
    }
}

private struct AgentScreenLanguageKey: EnvironmentKey {
    static let defaultValue: AgentScreenLanguage = .system
}

public extension EnvironmentValues {
    var agentScreenLanguage: AgentScreenLanguage {
        get { self[AgentScreenLanguageKey.self] }
        set { self[AgentScreenLanguageKey.self] = newValue }
    }
}

/// Safe resource bundle resolution working identically in packaged `AgentScreen.app`
/// bundles, `swift run`, and `swift test` (`Bundle.module`), with case-insensitive
/// `.lproj` matching (`zh-Hans.lproj` / `zh-hans.lproj`).
public enum AgentScreenResources: Sendable {
    private static let candidateNames = [
        "AgentScreen_AgentScreenKit",
        "AgentScreen_AgentScreen",
    ]

    public static let bundle: Bundle = {
        for name in candidateNames {
            if let resourceURL = Bundle.main.resourceURL?
                .appendingPathComponent("\(name).bundle"),
               let bundle = Bundle(url: resourceURL) {
                return bundle
            }
            let bundleURL = Bundle.main.bundleURL.appendingPathComponent("\(name).bundle")
            if let bundle = Bundle(url: bundleURL) {
                return bundle
            }
            if let url = Bundle.main.url(forResource: name, withExtension: "bundle"),
               let bundle = Bundle(url: url) {
                return bundle
            }
        }
        #if SWIFT_PACKAGE
        return Bundle.module
        #else
        return Bundle.main
        #endif
    }()

    public static func localizationBundle(for language: AgentScreenLanguage) -> Bundle {
        guard let code = language.lprojCode else {
            return bundle
        }
        for candidate in lprojCandidates(for: code) {
            if let path = bundle.path(forResource: candidate, ofType: "lproj"),
               let localized = Bundle(path: path) {
                return localized
            }
            let directURL = bundle.bundleURL.appendingPathComponent("\(candidate).lproj")
            if let localized = Bundle(url: directURL) {
                return localized
            }
        }
        return bundle
    }

    /// Loads the complete `.strings` dictionary for a specific language (for automated parity tests).
    public static func stringsTable(for language: AgentScreenLanguage) -> [String: String] {
        let code = language.lprojCode ?? "en"
        for candidate in lprojCandidates(for: code) {
            if let url = bundle.url(forResource: "Localizable", withExtension: "strings", subdirectory: "\(candidate).lproj"),
               let dict = NSDictionary(contentsOf: url) as? [String: String] {
                return dict
            }
            let direct = bundle.bundleURL
                .appendingPathComponent("\(candidate).lproj")
                .appendingPathComponent("Localizable.strings")
            if let dict = NSDictionary(contentsOf: direct) as? [String: String] {
                return dict
            }
        }
        if let url = localizationBundle(for: language).url(forResource: "Localizable", withExtension: "strings"),
           let dict = NSDictionary(contentsOf: url) as? [String: String] {
            return dict
        }
        return [:]
    }

    private static func lprojCandidates(for code: String) -> [String] {
        switch code.lowercased() {
        case "zh-hans", "zh_hans":
            return ["zh-Hans", "zh-hans", "zh_Hans"]
        case "en":
            return ["en", "EN", "Base"]
        default:
            return [code, code.lowercased()]
        }
    }
}

/// Typed localization lookup supporting runtime language switching and comma-free numeric formatting.
public enum L10n: Sendable {
    public static func text(_ key: String, language: AgentScreenLanguage = .system) -> String {
        let targetBundle = AgentScreenResources.localizationBundle(for: language)
        let value = targetBundle.localizedString(forKey: key, value: "\u{0000}", table: "Localizable")
        if value != "\u{0000}" {
            return value
        }
        let englishBundle = AgentScreenResources.localizationBundle(for: .en)
        return englishBundle.localizedString(forKey: key, value: key, table: "Localizable")
    }

    public static func format(_ key: String, language: AgentScreenLanguage = .system, _ arguments: CVarArg...) -> String {
        let template = text(key, language: language)
        return String(format: template, locale: nil, arguments: arguments)
    }
}

/// Concise helper used throughout AgentScreen views (supports optional runtime language override).
public func ui(_ key: String, language: AgentScreenLanguage = .system) -> String {
    L10n.text(key, language: language)
}

public func uiFormat(_ key: String, language: AgentScreenLanguage = .system, _ args: CVarArg...) -> String {
    let template = L10n.text(key, language: language)
    return String(format: template, locale: nil, arguments: args)
}
