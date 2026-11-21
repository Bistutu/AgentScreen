import AppKit

guard CommandLine.arguments.count == 2 else {
    fatalError("Usage: swift render-icon.swift output.png")
}
let side = 1024
let rgb = CGColorSpace(name: CGColorSpace.sRGB)!
let canvas = CGContext(data: nil, width: side, height: side, bitsPerComponent: 8,
                       bytesPerRow: 0, space: rgb, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
let ink = CGColor(red: 0.043, green: 0.066, blue: 0.086, alpha: 1)
let mint = CGColor(red: 0.58, green: 0.94, blue: 0.76, alpha: 1)

func shape(_ box: CGRect, radius: CGFloat) -> CGPath {
    CGPath(roundedRect: box, cornerWidth: radius, cornerHeight: radius, transform: nil)
}

canvas.setFillColor(mint)
canvas.addPath(shape(CGRect(x: 95, y: 95, width: 834, height: 834), radius: 195))
canvas.fillPath()
canvas.setStrokeColor(ink.copy(alpha: 0.5)!)
canvas.setLineWidth(34)
canvas.addPath(shape(CGRect(x: 220, y: 435, width: 434, height: 293), radius: 58))
canvas.strokePath()
canvas.setFillColor(ink)
canvas.addPath(shape(CGRect(x: 373, y: 297, width: 434, height: 293), radius: 58))
canvas.fillPath()

let bitmap = NSBitmapImageRep(cgImage: canvas.makeImage()!)
try bitmap.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: CommandLine.arguments[1]))
