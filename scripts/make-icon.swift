// Draws the application icon: a computer inside a computer.
// Usage: swift scripts/make-icon.swift <out.iconset>, then iconutil -c icns.
import AppKit

let out = URL(fileURLWithPath: CommandLine.arguments[1])
try FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)

func color(_ hex: Int) -> NSColor {
    NSColor(srgbRed: CGFloat(hex >> 16 & 255) / 255, green: CGFloat(hex >> 8 & 255) / 255,
            blue: CGFloat(hex & 255) / 255, alpha: 1)
}

func rounded(_ x: CGFloat, _ y: CGFloat, _ w: CGFloat, _ h: CGFloat, _ r: CGFloat) -> NSBezierPath {
    NSBezierPath(roundedRect: NSRect(x: x, y: y, width: w, height: h), xRadius: r, yRadius: r)
}

// All lengths are on a 1024 canvas with the origin at the bottom left.
func draw() {
    // The tile follows the macOS grid: 824 wide, leaving room for the shadow.
    let tile = rounded(100, 100, 824, 824, 186)
    NSGraphicsContext.saveGraphicsState()
    let shadow = NSShadow()
    shadow.shadowColor = NSColor.black.withAlphaComponent(0.3)
    shadow.shadowBlurRadius = 24
    shadow.shadowOffset = NSSize(width: 0, height: -10)
    shadow.set()
    color(0x2563eb).setFill()
    tile.fill()
    NSGraphicsContext.restoreGraphicsState()
    NSGradient(starting: color(0x1e3a8a), ending: color(0x3b82f6))!.draw(in: tile, angle: 90)

    NSColor.white.setFill()
    rounded(222, 368, 580, 400, 56).fill()
    rounded(478, 286, 68, 100, 8).fill()
    rounded(374, 258, 276, 48, 24).fill()
    color(0x172554).setFill()
    rounded(254, 400, 516, 336, 28).fill()

    color(0x60a5fa).setFill()
    rounded(352, 488, 320, 200, 30).fill()
    rounded(490, 448, 44, 48, 4).fill()
    rounded(440, 432, 144, 28, 14).fill()
    color(0xdbeafe).setFill()
    rounded(374, 510, 276, 156, 14).fill()
}

for points in [16, 32, 128, 256, 512] {
    for scale in [1, 2] {
        let pixels = points * scale
        let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: pixels, pixelsHigh: pixels,
                                      bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                                      colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
        let transform = NSAffineTransform()
        transform.scale(by: CGFloat(pixels) / 1024)
        transform.concat()
        draw()
        NSGraphicsContext.restoreGraphicsState()
        let name = "icon_\(points)x\(points)\(scale == 2 ? "@2x" : "").png"
        try bitmap.representation(using: .png, properties: [:])!.write(to: out.appendingPathComponent(name))
    }
}
