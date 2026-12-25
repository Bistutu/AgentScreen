import AppKit
import CoreGraphics

guard CommandLine.arguments.count == 2 else {
    fputs("Usage: swift render-icon.swift <output.png>\n", stderr)
    exit(2)
}

let side = 1024
let size = CGFloat(side)
let colorSpace = CGColorSpace(name: CGColorSpace.sRGB)!
guard let ctx = CGContext(
    data: nil,
    width: side,
    height: side,
    bitsPerComponent: 8,
    bytesPerRow: 0,
    space: colorSpace,
    bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
) else {
    fatalError("Could not create graphics context")
}

ctx.setAllowsAntialiasing(true)
ctx.setShouldAntialias(true)
ctx.interpolationQuality = .high

func rgba(_ r: CGFloat, _ g: CGFloat, _ b: CGFloat, _ a: CGFloat = 1.0) -> CGColor {
    CGColor(colorSpace: colorSpace, components: [r, g, b, a])!
}

/// Smooth macOS-style continuous superellipse squircle path.
func squirclePath(in rect: CGRect, cornerRadius: CGFloat) -> CGPath {
    let bezier = NSBezierPath(roundedRect: rect, xRadius: cornerRadius, yRadius: cornerRadius)
    let path = CGMutablePath()
    var pts = [NSPoint](repeating: .zero, count: 3)
    for idx in 0..<bezier.elementCount {
        switch bezier.element(at: idx, associatedPoints: &pts) {
        case .moveTo:
            path.move(to: pts[0])
        case .lineTo:
            path.addLine(to: pts[0])
        case .curveTo, .cubicCurveTo:
            path.addCurve(to: pts[2], control1: pts[0], control2: pts[1])
        case .quadraticCurveTo:
            path.addQuadCurve(to: pts[1], control: pts[0])
        case .closePath:
            path.closeSubpath()
        @unknown default:
            break
        }
    }
    return path
}

func roundedRect(_ rect: CGRect, radius: CGFloat) -> CGPath {
    CGPath(roundedRect: rect, cornerWidth: radius, cornerHeight: radius, transform: nil)
}

// 1. Base macOS icon squircle (824x824 centered inside 1024x1024 canvas with subtle ambient shadow)
let iconRect = CGRect(x: 100, y: 100, width: 824, height: 824)
let iconPath = squirclePath(in: iconRect, cornerRadius: 186)

ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -18), blur: 34, color: rgba(0, 0, 0, 0.34))
ctx.addPath(iconPath)
ctx.setFillColor(rgba(0.08, 0.09, 0.12, 1.0))
ctx.fillPath()
ctx.restoreGState()

// Clip to squircle interior for anodized obsidian body
ctx.saveGState()
ctx.addPath(iconPath)
ctx.clip()

// Satin anodized graphite-obsidian gradient
let bgGradient = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(0.145, 0.165, 0.212, 1.0), // #252A36 top-left satin
        rgba(0.086, 0.096, 0.122, 1.0), // #16181F mid
        rgba(0.055, 0.062, 0.082, 1.0), // #0E1015 bottom-right
    ] as CFArray,
    locations: [0.0, 0.55, 1.0]
)!
ctx.drawLinearGradient(
    bgGradient,
    start: CGPoint(x: iconRect.minX, y: iconRect.maxY),
    end: CGPoint(x: iconRect.maxX, y: iconRect.minY),
    options: []
)

// Subtle radial cobalt studio glow behind the virtual display plane
let ambientGlow = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(0.24, 0.49, 0.96, 0.26),
        rgba(0.18, 0.42, 0.92, 0.08),
        rgba(0.18, 0.42, 0.92, 0.00),
    ] as CFArray,
    locations: [0.0, 0.48, 1.0]
)!
ctx.drawRadialGradient(
    ambientGlow,
    startCenter: CGPoint(x: 615, y: 415),
    startRadius: 0,
    endCenter: CGPoint(x: 600, y: 430),
    endRadius: 430,
    options: []
)

// Subtle precision architectural grid lines
ctx.saveGState()
ctx.setStrokeColor(rgba(1, 1, 1, 0.032))
ctx.setLineWidth(2)
for step in stride(from: 180.0, through: 844.0, by: 64.0) {
    ctx.move(to: CGPoint(x: step, y: iconRect.minY))
    ctx.addLine(to: CGPoint(x: step, y: iconRect.maxY))
    ctx.move(to: CGPoint(x: iconRect.minX, y: step))
    ctx.addLine(to: CGPoint(x: iconRect.maxX, y: step))
}
ctx.strokePath()
ctx.restoreGState()

// 2. Rear Display Plane (Host Workspace Frame — frosted translucent slate glass)
let rearRect = CGRect(x: 204, y: 438, width: 454, height: 306)
let rearPath = roundedRect(rearRect, radius: 42)

ctx.saveGState()
ctx.addPath(rearPath)
ctx.setFillColor(rgba(1, 1, 1, 0.075))
ctx.fillPath()
ctx.restoreGState()

ctx.saveGState()
ctx.addPath(rearPath)
ctx.clip()
let rearGrad = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(1, 1, 1, 0.13),
        rgba(1, 1, 1, 0.03),
    ] as CFArray,
    locations: [0.0, 1.0]
)!
ctx.drawLinearGradient(
    rearGrad,
    start: CGPoint(x: rearRect.minX, y: rearRect.maxY),
    end: CGPoint(x: rearRect.maxX, y: rearRect.minY),
    options: []
)
ctx.restoreGState()

ctx.saveGState()
ctx.addPath(rearPath)
ctx.setStrokeColor(rgba(1, 1, 1, 0.28))
ctx.setLineWidth(9)
ctx.strokePath()
ctx.restoreGState()

// 3. Front Display Plane (AgentScreen Virtual Display — brushed aluminum bezel + optical cobalt screen)
let frontOuter = CGRect(x: 356, y: 278, width: 472, height: 320)
let frontOuterPath = roundedRect(frontOuter, radius: 44)

ctx.saveGState()
ctx.setShadow(offset: CGSize(width: -10, height: -24), blur: 48, color: rgba(0, 0, 0, 0.58))
ctx.addPath(frontOuterPath)
ctx.setFillColor(rgba(0.92, 0.95, 0.99, 1.0))
ctx.fillPath()
ctx.restoreGState()

ctx.saveGState()
ctx.addPath(frontOuterPath)
ctx.clip()
let bezelGrad = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(0.970, 0.980, 0.996, 1.0),
        rgba(0.790, 0.830, 0.895, 1.0),
    ] as CFArray,
    locations: [0.0, 1.0]
)!
ctx.drawLinearGradient(
    bezelGrad,
    start: CGPoint(x: frontOuter.minX, y: frontOuter.maxY),
    end: CGPoint(x: frontOuter.maxX, y: frontOuter.minY),
    options: []
)
ctx.restoreGState()

// Inner Cobalt Optical Screen (concentric radius: 44 - 14 = 30)
let bezelInset: CGFloat = 14
let screenRect = frontOuter.insetBy(dx: bezelInset, dy: bezelInset)
let screenPath = roundedRect(screenRect, radius: 30)

ctx.saveGState()
ctx.addPath(screenPath)
ctx.clip()

let screenGrad = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(0.320, 0.576, 1.000, 1.0), // #5293FF luminous cobalt top-left
        rgba(0.157, 0.396, 0.914, 1.0), // #2865E9 optical cobalt mid
        rgba(0.094, 0.247, 0.698, 1.0), // #183FB2 deep optical indigo bottom-right
    ] as CFArray,
    locations: [0.0, 0.54, 1.0]
)!
ctx.drawLinearGradient(
    screenGrad,
    start: CGPoint(x: screenRect.minX, y: screenRect.maxY),
    end: CGPoint(x: screenRect.maxX, y: screenRect.minY),
    options: []
)

// Soft anti-reflective studio softbox sheen
let softboxGrad = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(1, 1, 1, 0.22),
        rgba(1, 1, 1, 0.06),
        rgba(1, 1, 1, 0.00),
    ] as CFArray,
    locations: [0.0, 0.45, 1.0]
)!
ctx.drawRadialGradient(
    softboxGrad,
    startCenter: CGPoint(x: screenRect.minX + 64, y: screenRect.maxY - 36),
    startRadius: 0,
    endCenter: CGPoint(x: screenRect.minX + 120, y: screenRect.maxY - 80),
    endRadius: 310,
    options: []
)

ctx.setStrokeColor(rgba(0.04, 0.10, 0.30, 0.42))
ctx.setLineWidth(4)
ctx.addPath(screenPath)
ctx.strokePath()

// Subtle hardware live LED pip in top-right corner
let pipCenter = CGPoint(x: screenRect.maxX - 38, y: screenRect.maxY - 36)
let pipGlow = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(0.204, 0.827, 0.600, 0.55),
        rgba(0.204, 0.827, 0.600, 0.12),
        rgba(0.204, 0.827, 0.600, 0.00),
    ] as CFArray,
    locations: [0.0, 0.45, 1.0]
)!
ctx.drawRadialGradient(pipGlow, startCenter: pipCenter, startRadius: 0, endCenter: pipCenter, endRadius: 32, options: [])

let pipRect = CGRect(x: pipCenter.x - 11.5, y: pipCenter.y - 11.5, width: 23, height: 23)
ctx.setFillColor(rgba(0.22, 0.86, 0.63, 1.0)) // #38DBA0 Signal Emerald LED
ctx.fillEllipse(in: pipRect)
let pipSpec = CGRect(x: pipCenter.x - 5.5, y: pipCenter.y + 1.5, width: 6.5, height: 6.5)
ctx.setFillColor(rgba(1, 1, 1, 0.55))
ctx.fillEllipse(in: pipSpec)
ctx.restoreGState()

// Minimalist anodized stand bar beneath front display
let frontStand = roundedRect(CGRect(x: 526, y: 232, width: 132, height: 15), radius: 7.5)
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -4), blur: 10, color: rgba(0, 0, 0, 0.45))
ctx.addPath(frontStand)
ctx.setFillColor(rgba(0.86, 0.90, 0.96, 0.76))
ctx.fillPath()
ctx.restoreGState()

// 4. Outer Squircle Specular Rim Light
ctx.saveGState()
let rimPath = squirclePath(in: iconRect.insetBy(dx: 3, dy: 3), cornerRadius: 183)
ctx.addPath(rimPath)
ctx.setLineWidth(6)
ctx.replacePathWithStrokedPath()
ctx.clip()
let rimGrad = CGGradient(
    colorsSpace: colorSpace,
    colors: [
        rgba(1, 1, 1, 0.24),
        rgba(1, 1, 1, 0.06),
        rgba(0, 0, 0, 0.25),
    ] as CFArray,
    locations: [0.0, 0.45, 1.0]
)!
ctx.drawLinearGradient(
    rimGrad,
    start: CGPoint(x: iconRect.midX, y: iconRect.maxY),
    end: CGPoint(x: iconRect.midX, y: iconRect.minY),
    options: []
)
ctx.restoreGState()

ctx.restoreGState() // End squircle interior clip

guard let image = ctx.makeImage() else {
    fatalError("Could not render icon image")
}
let bitmap = NSBitmapImageRep(cgImage: image)
bitmap.size = NSSize(width: size, height: size)
guard let pngData = bitmap.representation(using: .png, properties: [:]) else {
    fatalError("Could not encode PNG icon")
}
try pngData.write(to: URL(fileURLWithPath: CommandLine.arguments[1]), options: .atomic)
