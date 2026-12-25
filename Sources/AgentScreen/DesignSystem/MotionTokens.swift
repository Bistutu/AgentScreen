import SwiftUI

/// Environment flag allowing deterministic resting-state offscreen UI snapshots.
private struct AgentScreenAnimationsEnabledKey: EnvironmentKey {
    static let defaultValue = true
}

public extension EnvironmentValues {
    var agentScreenAnimationsEnabled: Bool {
        get { self[AgentScreenAnimationsEnabledKey.self] }
        set { self[AgentScreenAnimationsEnabledKey.self] = newValue }
    }
}

/// Semantic motion intents mapped to physically tuned SwiftUI curves and strict
/// `accessibilityReduceMotion` fallbacks.
public enum MotionKind: String, CaseIterable, Sendable {
    case snappy
    case smooth
    case gentle
    case bouncyMicro
    case shutterFlash
    case livePulse
}

/// Dedicated Motion System for AgentScreen.
/// Every animated transition routes through `MotionTokens.resolve(...)` so reduced-motion
/// preferences and deterministic snapshot rendering are honored universally.
public enum MotionTokens: Sendable {
    public static let hover = Animation.easeOut(duration: 0.12)
    public static let press = Animation.easeOut(duration: 0.14)
    public static let snappy = Animation.spring(duration: 0.22, bounce: 0)
    public static let smooth = Animation.spring(duration: 0.28, bounce: 0)
    public static let gentle = Animation.spring(duration: 0.30, bounce: 0)
    public static let bouncyMicro = Animation.spring(response: 0.26, dampingFraction: 0.78)
    public static let shutterFlash = Animation.easeOut(duration: 0.22)
    public static let livePulse = Animation.easeInOut(duration: 2.2).repeatForever(autoreverses: true)
    public static let reducedCrossfade = Animation.easeOut(duration: 0.12)

    public static let toastAutoDismissDelay: Duration = .milliseconds(2600)
    public static let shutterFlashDuration: Duration = .milliseconds(220)

    /// Resolves a semantic motion kind into a concrete `Animation?`, honoring both
    /// `accessibilityReduceMotion` and `agentScreenAnimationsEnabled`.
    public static func resolve(
        _ kind: MotionKind,
        reduceMotion: Bool,
        animationsEnabled: Bool = true
    ) -> Animation? {
        guard animationsEnabled else { return nil }
        if reduceMotion {
            switch kind {
            case .livePulse, .bouncyMicro, .shutterFlash:
                return nil
            case .snappy, .smooth, .gentle:
                return reducedCrossfade
            }
        }
        switch kind {
        case .snappy: return snappy
        case .smooth: return smooth
        case .gentle: return gentle
        case .bouncyMicro: return bouncyMicro
        case .shutterFlash: return shutterFlash
        case .livePulse: return livePulse
        }
    }

    /// Hover feedback animation (color/opacity-only, safe under reduced motion).
    public static func hoverAnimation(animationsEnabled: Bool = true) -> Animation? {
        animationsEnabled ? hover : nil
    }

    /// Tactile pointer-down press animation respecting reduced motion and snapshot mode.
    public static func pressAnimation(reduceMotion: Bool, animationsEnabled: Bool = true) -> Animation? {
        guard animationsEnabled else { return nil }
        return reduceMotion ? reducedCrossfade : press
    }

    /// Whether spatial transforms (scale, offset, slide) are permitted.
    public static func allowsSpatialMotion(reduceMotion: Bool, animationsEnabled: Bool = true) -> Bool {
        animationsEnabled && !reduceMotion
    }

    /// Whether subtle looping live-signal breathing is permitted.
    public static func allowsPulse(reduceMotion: Bool, animationsEnabled: Bool = true) -> Bool {
        animationsEnabled && !reduceMotion
    }

    /// Card / tile entrance & exit transition respecting reduced motion.
    public static func cardTransition(reduceMotion: Bool, animationsEnabled: Bool = true) -> AnyTransition {
        guard allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled) else {
            return .opacity
        }
        return .asymmetric(
            insertion: .opacity
                .combined(with: .scale(scale: 0.96, anchor: .center))
                .combined(with: .offset(y: 6)),
            removal: .opacity
                .combined(with: .scale(scale: 0.97, anchor: .center))
        )
    }

    /// Floating banner / toast transition respecting reduced motion (asymmetric Sonner-style).
    public static func floatingTransition(reduceMotion: Bool, animationsEnabled: Bool = true) -> AnyTransition {
        guard allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled) else {
            return .opacity
        }
        return .asymmetric(
            insertion: .opacity
                .combined(with: .scale(scale: 0.95, anchor: .bottom))
                .combined(with: .offset(y: 10)),
            removal: .opacity
                .combined(with: .scale(scale: 0.97, anchor: .bottom))
        )
    }

    /// Tactile button compression scale when pressed.
    public static func pressScale(isPressed: Bool, reduceMotion: Bool, animationsEnabled: Bool = true) -> CGFloat {
        guard isPressed, allowsSpatialMotion(reduceMotion: reduceMotion, animationsEnabled: animationsEnabled) else {
            return 1.0
        }
        return 0.97
    }
}

public extension View {
    func studioAnimation<V: Equatable>(_ kind: MotionKind, value: V) -> some View {
        modifier(StudioAnimationModifier(kind: kind, value: value))
    }
}

private struct StudioAnimationModifier<V: Equatable>: ViewModifier {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.agentScreenAnimationsEnabled) private var animationsEnabled
    let kind: MotionKind
    let value: V

    func body(content: Content) -> some View {
        content.animation(
            MotionTokens.resolve(kind, reduceMotion: reduceMotion, animationsEnabled: animationsEnabled),
            value: value
        )
    }
}
