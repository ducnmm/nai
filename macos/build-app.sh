#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP_NAME="Nai"
DIST="$ROOT/dist/${APP_NAME}.app"
CONTENTS="$DIST/Contents"
MACOS="$CONTENTS/MacOS"
RES="$CONTENTS/Resources"

rm -rf "$DIST"
mkdir -p "$MACOS" "$RES"

echo "==> Compiling native Swift menu bar app (Nai.app)..."
swiftc -O -swift-version 5 \
  -parse-as-library \
  -framework AppKit \
  -framework SwiftUI \
  -framework WebKit \
  -o "$MACOS/$APP_NAME" \
  "$ROOT/macos/Sources/Models.swift" \
  "$ROOT/macos/Sources/BoxManager.swift" \
  "$ROOT/macos/Sources/MirrorWindow.swift" \
  "$ROOT/macos/Sources/AppDelegate.swift"

echo "==> Generating AppIcon.icns..."
ICONSET="$ROOT/.build/AppIcon.iconset"
rm -rf "$ICONSET"
mkdir -p "$ICONSET"

swift - "$ICONSET" <<'SWIFT'
import AppKit
import CoreGraphics
import SwiftUI

let outDir = CommandLine.arguments[1]

func appleSquirclePath(in rect: CGRect) -> CGPath {
    return RoundedRectangle(cornerRadius: rect.width * 0.262, style: .continuous).path(in: rect).cgPath
}

func makeBarPath(from p1: CGPoint, to p2: CGPoint, width: CGFloat) -> CGPath {
    let dx = p2.x - p1.x, dy = p2.y - p1.y
    let length = hypot(dx, dy)
    let angle = atan2(dy, dx)
    let r = width / 2.0
    var t = CGAffineTransform(translationX: p1.x, y: p1.y).rotated(by: angle)
    return CGPath(roundedRect: CGRect(x: -r, y: -r, width: length + width, height: width), cornerWidth: r, cornerHeight: r, transform: &t)
}

func drawGlassBar(ctx: CGContext, from p1: CGPoint, to p2: CGPoint, width: CGFloat, alphaTop: CGFloat, alphaBot: CGFloat) {
    let pill = makeBarPath(from: p1, to: p2, width: width)
    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    let opts: CGGradientDrawingOptions = [.drawsBeforeStartLocation, .drawsAfterEndLocation]

    // Crisp diffused blue drop shadow right beneath each frosted bar
    ctx.saveGState()
    let shadowColor = CGColor(colorSpace: cs, components: [0.00, 0.16, 0.56, 0.42])!
    ctx.setShadow(offset: CGSize(width: 0, height: -width * 0.16), blur: width * 0.34, color: shadowColor)
    ctx.addPath(pill)
    ctx.setFillColor(CGColor(colorSpace: cs, components: [0.90, 0.97, 1.00, 0.28])!)
    ctx.fillPath()
    ctx.restoreGState()

    // Bright icy-white frosted-glass capsule body (luminous additive overlap where bars cross)
    ctx.saveGState()
    ctx.addPath(pill)
    ctx.clip()
    let bb = pill.boundingBoxOfPath
    let tint: [CGColor] = [
        CGColor(colorSpace: cs, components: [0.98, 0.995, 1.00, alphaTop])!,
        CGColor(colorSpace: cs, components: [0.87, 0.96, 1.00, (alphaTop + alphaBot) * 0.50])!,
        CGColor(colorSpace: cs, components: [0.76, 0.92, 1.00, alphaBot])!,
    ]
    if let g = CGGradient(colorsSpace: cs, colors: tint as CFArray, locations: [0.0, 0.50, 1.0]) {
        ctx.drawLinearGradient(g, start: CGPoint(x: bb.midX, y: bb.maxY), end: CGPoint(x: bb.midX, y: bb.minY), options: opts)
    }
    ctx.restoreGState()

    // Fine Liquid Glass specular edge
    ctx.saveGState()
    ctx.addPath(pill)
    ctx.setLineWidth(max(0.7, width * 0.026))
    ctx.replacePathWithStrokedPath()
    ctx.clip()
    let edgeColors: [CGColor] = [
        CGColor(colorSpace: cs, components: [1.0, 1.0, 1.0, 0.85])!,
        CGColor(colorSpace: cs, components: [1.0, 1.0, 1.0, 0.25])!,
        CGColor(colorSpace: cs, components: [1.0, 1.0, 1.0, 0.45])!,
    ]
    if let eg = CGGradient(colorsSpace: cs, colors: edgeColors as CFArray, locations: [0.0, 0.55, 1.0]) {
        ctx.drawLinearGradient(eg, start: CGPoint(x: bb.midX, y: bb.maxY), end: CGPoint(x: bb.midX, y: bb.minY), options: opts)
    }
    ctx.restoreGState()
}

func renderIcon(size: Int) -> Data {
    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    let ctx = CGContext(
        data: nil,
        width: size,
        height: size,
        bitsPerComponent: 8,
        bytesPerRow: 0,
        space: cs,
        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
    )!
    ctx.interpolationQuality = .high
    ctx.setAllowsAntialiasing(true)
    ctx.setShouldAntialias(true)
    let opts: CGGradientDrawingOptions = [.drawsBeforeStartLocation, .drawsAfterEndLocation]

    let s = CGFloat(size)
    let pad = s * 0.095
    let cardRect = CGRect(x: pad, y: pad, width: s - pad * 2, height: s - pad * 2)
    let cardPath = appleSquirclePath(in: cardRect)

    // Soft ambient shadow under macOS squircle
    ctx.saveGState()
    ctx.setShadow(
        offset: CGSize(width: 0, height: -s * 0.018),
        blur: s * 0.045,
        color: CGColor(colorSpace: cs, components: [0.0, 0.0, 0.0, 0.24])!
    )
    ctx.addPath(cardPath)
    ctx.setFillColor(CGColor(colorSpace: cs, components: [0.00, 0.47, 0.93, 1.0])!)
    ctx.fillPath()
    ctx.restoreGState()

    // Exact Apple macOS Tahoe App Store Liquid Glass backdrop
    ctx.saveGState()
    ctx.addPath(cardPath)
    ctx.clip()

    // 1. Rich pure azure-to-royal vertical gradient (#008DF2 -> #0077EC -> #1961E5)
    let bgColors: [CGColor] = [
        CGColor(colorSpace: cs, components: [0.000, 0.553, 0.949, 1.0])!, // #008DF2 top
        CGColor(colorSpace: cs, components: [0.000, 0.514, 0.933, 1.0])!, // #0083EE upper
        CGColor(colorSpace: cs, components: [0.000, 0.467, 0.925, 1.0])!, // #0077EC mid
        CGColor(colorSpace: cs, components: [0.043, 0.416, 0.906, 1.0])!, // #0B6AE7 lower
        CGColor(colorSpace: cs, components: [0.098, 0.380, 0.898, 1.0])!, // #1961E5 bottom
    ]
    if let bgGrad = CGGradient(colorsSpace: cs, colors: bgColors as CFArray, locations: [0.0, 0.25, 0.50, 0.75, 1.0]) {
        ctx.drawLinearGradient(bgGrad, start: CGPoint(x: cardRect.midX, y: cardRect.maxY), end: CGPoint(x: cardRect.midX, y: cardRect.minY), options: opts)
    }

    // 2. Curved glass perimeter shading (slightly deeper blue along left/right curved bevels, zero harsh border)
    ctx.saveGState()
    let sideDarkPath = CGMutablePath()
    sideDarkPath.addRect(cardRect.insetBy(dx: -s * 0.2, dy: -s * 0.2))
    sideDarkPath.addPath(cardPath)
    ctx.setShadow(
        offset: .zero,
        blur: cardRect.width * 0.018,
        color: CGColor(colorSpace: cs, components: [0.00, 0.20, 0.66, 0.36])!
    )
    ctx.addPath(sideDarkPath)
    ctx.setFillColor(CGColor(colorSpace: cs, components: [0.00, 0.20, 0.66, 1.0])!)
    ctx.fillPath(using: .evenOdd)
    ctx.restoreGState()

    // 3. Delicate Liquid Glass TOP cyan meniscus specular glow (only top curve, zero side seam)
    ctx.saveGState()
    let topEdgePath = CGMutablePath()
    topEdgePath.addRect(cardRect.insetBy(dx: -s * 0.2, dy: -s * 0.2))
    var topShift = CGAffineTransform(translationX: 0, y: -cardRect.height * 0.007)
    if let shifted = cardPath.copy(using: &topShift) {
        topEdgePath.addPath(shifted)
    }
    ctx.setShadow(
        offset: CGSize(width: 0, height: -cardRect.height * 0.005),
        blur: cardRect.width * 0.016,
        color: CGColor(colorSpace: cs, components: [0.10, 0.86, 1.00, 0.62])!
    )
    ctx.addPath(topEdgePath)
    ctx.setFillColor(CGColor(colorSpace: cs, components: [0.30, 0.96, 1.00, 0.55])!)
    ctx.fillPath(using: .evenOdd)
    ctx.restoreGState()

    // 4. Delicate Liquid Glass BOTTOM sky-blue bounce light (only bottom curve, zero side seam)
    ctx.saveGState()
    let botEdgePath = CGMutablePath()
    botEdgePath.addRect(cardRect.insetBy(dx: -s * 0.2, dy: -s * 0.2))
    var botShift = CGAffineTransform(translationX: 0, y: cardRect.height * 0.006)
    if let shifted = cardPath.copy(using: &botShift) {
        botEdgePath.addPath(shifted)
    }
    ctx.setShadow(
        offset: CGSize(width: 0, height: cardRect.height * 0.005),
        blur: cardRect.width * 0.014,
        color: CGColor(colorSpace: cs, components: [0.32, 0.64, 1.00, 0.55])!
    )
    ctx.addPath(botEdgePath)
    ctx.setFillColor(CGColor(colorSpace: cs, components: [0.42, 0.72, 1.00, 0.50])!)
    ctx.fillPath(using: .evenOdd)
    ctx.restoreGState()

    // 3 overlapping translucent frosted-glass capsule bars forming "N"
    // Scaled to ~65% of card height to optically match Apple's App Store "A" on the macOS Dock
    let cx = cardRect.midX, cy = cardRect.midY, cw = cardRect.width
    let barW = cw * 0.104
    let dx = cw * 0.180
    let dyJ = cw * 0.160
    let jTL = CGPoint(x: cx - dx, y: cy + dyJ)
    let jBR = CGPoint(x: cx + dx, y: cy - dyJ)

    let vPoke = barW * 0.92
    let dPoke = barW * 0.95
    let topY = jTL.y + vPoke
    let botY = jBR.y - vPoke

    let leftBot  = CGPoint(x: cx - dx, y: botY)
    let leftTop  = CGPoint(x: cx - dx, y: topY)
    let rightBot = CGPoint(x: cx + dx, y: botY)
    let rightTop = CGPoint(x: cx + dx, y: topY)

    let dlen = hypot(jBR.x - jTL.x, jBR.y - jTL.y)
    let ux = (jBR.x - jTL.x) / dlen
    let uy = (jBR.y - jTL.y) / dlen
    let diagStart = CGPoint(x: jTL.x - ux * dPoke, y: jTL.y - uy * dPoke)
    let diagEnd   = CGPoint(x: jBR.x + ux * dPoke, y: jBR.y + uy * dPoke)

    drawGlassBar(ctx: ctx, from: leftBot,   to: leftTop,   width: barW, alphaTop: 0.84, alphaBot: 0.70)
    drawGlassBar(ctx: ctx, from: rightBot,  to: rightTop,  width: barW, alphaTop: 0.84, alphaBot: 0.70)
    drawGlassBar(ctx: ctx, from: diagStart, to: diagEnd,   width: barW, alphaTop: 0.88, alphaBot: 0.75)

    ctx.restoreGState()
    let cgImg = ctx.makeImage()!
    let rep = NSBitmapImageRep(cgImage: cgImg)
    return rep.representation(using: .png, properties: [:])!
}

let sizes = [
    ("icon_16x16.png", 16), ("icon_16x16@2x.png", 32),
    ("icon_32x32.png", 32), ("icon_32x32@2x.png", 64),
    ("icon_128x128.png", 128), ("icon_128x128@2x.png", 256),
    ("icon_256x256.png", 256), ("icon_256x256@2x.png", 512),
    ("icon_512x512.png", 512), ("icon_512x512@2x.png", 1024),
]
for (name, px) in sizes {
    try! renderIcon(size: px).write(to: URL(fileURLWithPath: "\(outDir)/\(name)"))
}
SWIFT

iconutil -c icns "$ICONSET" -o "$RES/AppIcon.icns"
rm -rf "$ICONSET"

cat > "$CONTENTS/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>en</string>
    <key>CFBundleExecutable</key>
    <string>Nai</string>
    <key>CFBundleIconFile</key>
    <string>AppIcon</string>
    <key>CFBundleIdentifier</key>
    <string>dev.nai.app</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>Nai</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>0.2.0</string>
    <key>CFBundleVersion</key>
    <string>1</string>
    <key>LSMinimumSystemVersion</key>
    <string>14.0</string>
    <key>LSUIElement</key>
    <true/>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>NSAppTransportSecurity</key>
    <dict>
        <key>NSAllowsLocalNetworking</key>
        <true/>
    </dict>
    <key>CFBundleURLTypes</key>
    <array>
        <dict>
            <key>CFBundleURLName</key>
            <string>dev.nai.url</string>
            <key>CFBundleURLSchemes</key>
            <array>
                <string>nai</string>
            </array>
        </dict>
    </array>
</dict>
</plist>
PLIST

codesign --force --deep --sign - "$DIST" >/dev/null 2>&1 || true

mkdir -p "$HOME/Applications"
rm -rf "$HOME/Applications/${APP_NAME}.app"
cp -R "$DIST" "$HOME/Applications/${APP_NAME}.app"

echo "✔ Installed native Mac app: $HOME/Applications/${APP_NAME}.app"
ls -lh "$MACOS/$APP_NAME"
du -sh "$HOME/Applications/${APP_NAME}.app"
