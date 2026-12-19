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
    return RoundedRectangle(cornerRadius: rect.width * 0.2237, style: .continuous).path(in: rect).cgPath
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
    let cs = CGColorSpaceCreateDeviceRGB()
    let opts: CGGradientDrawingOptions = [.drawsBeforeStartLocation, .drawsAfterEndLocation]

    ctx.saveGState()
    let shadowColor = NSColor(red: 0.03, green: 0.14, blue: 0.48, alpha: 0.34).cgColor
    ctx.setShadow(offset: CGSize(width: 0, height: -width * 0.16), blur: width * 0.38, color: shadowColor)
    ctx.addPath(pill)
    ctx.setFillColor(NSColor(red: 0.90, green: 0.96, blue: 1.0, alpha: 0.22).cgColor)
    ctx.fillPath()
    ctx.restoreGState()

    ctx.saveGState()
    ctx.addPath(pill)
    ctx.clip()
    let bb = pill.boundingBoxOfPath
    let tint: [CGColor] = [
        NSColor(red: 0.97, green: 0.99, blue: 1.00, alpha: alphaTop).cgColor,
        NSColor(red: 0.86, green: 0.95, blue: 1.00, alpha: (alphaTop + alphaBot) * 0.50).cgColor,
        NSColor(red: 0.78, green: 0.91, blue: 1.00, alpha: alphaBot).cgColor,
    ]
    if let g = CGGradient(colorsSpace: cs, colors: tint as CFArray, locations: [0.0, 0.52, 1.0]) {
        ctx.drawLinearGradient(g, start: CGPoint(x: bb.midX, y: bb.maxY), end: CGPoint(x: bb.midX, y: bb.minY), options: opts)
    }
    ctx.restoreGState()

    ctx.saveGState()
    ctx.addPath(pill)
    ctx.setLineWidth(max(0.8, width * 0.028))
    ctx.replacePathWithStrokedPath()
    ctx.clip()
    let edgeColors = [
        NSColor.white.withAlphaComponent(0.78).cgColor,
        NSColor.white.withAlphaComponent(0.24).cgColor,
        NSColor.white.withAlphaComponent(0.46).cgColor,
    ] as CFArray
    if let eg = CGGradient(colorsSpace: cs, colors: edgeColors, locations: [0.0, 0.55, 1.0]) {
        ctx.drawLinearGradient(eg, start: CGPoint(x: bb.midX, y: bb.maxY), end: CGPoint(x: bb.midX, y: bb.minY), options: opts)
    }
    ctx.restoreGState()
}

func renderIcon(size: Int) -> Data {
    let rep = NSBitmapImageRep(
        bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0
    )!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    let ctx = NSGraphicsContext.current!.cgContext
    let cs = CGColorSpaceCreateDeviceRGB()
    let opts: CGGradientDrawingOptions = [.drawsBeforeStartLocation, .drawsAfterEndLocation]

    let s = CGFloat(size)
    let pad = s * 0.095
    let cardRect = CGRect(x: pad, y: pad, width: s - pad * 2, height: s - pad * 2)
    let cardPath = appleSquirclePath(in: cardRect)

    // Ambient shadow under macOS squircle
    ctx.saveGState()
    ctx.setShadow(offset: CGSize(width: 0, height: -s * 0.022), blur: s * 0.055, color: NSColor.black.withAlphaComponent(0.28).cgColor)
    ctx.addPath(cardPath)
    ctx.setFillColor(NSColor(red: 0.14, green: 0.45, blue: 0.96, alpha: 1.0).cgColor)
    ctx.fillPath()
    ctx.restoreGState()

    // Liquid Glass sky-to-cobalt blue backdrop
    ctx.saveGState()
    ctx.addPath(cardPath)
    ctx.clip()

    let bgColors: [CGColor] = [
        NSColor(red: 0.13, green: 0.64, blue: 1.00, alpha: 1.0).cgColor,
        NSColor(red: 0.14, green: 0.45, blue: 0.97, alpha: 1.0).cgColor,
        NSColor(red: 0.18, green: 0.34, blue: 0.91, alpha: 1.0).cgColor,
    ]
    if let bgGrad = CGGradient(colorsSpace: cs, colors: bgColors as CFArray, locations: [0.0, 0.55, 1.0]) {
        ctx.drawLinearGradient(bgGrad, start: CGPoint(x: cardRect.midX, y: cardRect.maxY), end: CGPoint(x: cardRect.midX, y: cardRect.minY), options: opts)
    }

    let glowColor = NSColor(red: 0.52, green: 0.92, blue: 1.0, alpha: 0.32).cgColor
    if let rad = CGGradient(colorsSpace: cs, colors: [glowColor, NSColor.clear.cgColor] as CFArray, locations: [0.0, 1.0]) {
        ctx.drawRadialGradient(rad, startCenter: CGPoint(x: cardRect.midX, y: cardRect.maxY), startRadius: 0, endCenter: CGPoint(x: cardRect.midX, y: cardRect.maxY), endRadius: cardRect.width * 0.62, options: [])
    }

    // Subtle Liquid Glass inner rim
    ctx.saveGState()
    ctx.addPath(cardPath)
    ctx.setLineWidth(max(0.8, cardRect.width * 0.014))
    ctx.replacePathWithStrokedPath()
    ctx.clip()
    let rimColors: [CGColor] = [
        NSColor(red: 0.68, green: 0.96, blue: 1.0, alpha: 0.78).cgColor,
        NSColor(red: 0.38, green: 0.72, blue: 1.0, alpha: 0.18).cgColor,
        NSColor(red: 0.52, green: 0.72, blue: 1.0, alpha: 0.42).cgColor,
    ]
    if let rimGrad = CGGradient(colorsSpace: cs, colors: rimColors as CFArray, locations: [0.0, 0.5, 1.0]) {
        ctx.drawLinearGradient(rimGrad, start: CGPoint(x: cardRect.midX, y: cardRect.maxY), end: CGPoint(x: cardRect.midX, y: cardRect.minY), options: opts)
    }
    ctx.restoreGState()

    // 3 overlapping translucent frosted-glass capsule bars forming "N"
    let cx = cardRect.midX, cy = cardRect.midY, cw = cardRect.width
    let barW = cw * 0.124
    let dx = cw * 0.215
    let dyJ = cw * 0.175
    let jTL = CGPoint(x: cx - dx, y: cy + dyJ)
    let jBR = CGPoint(x: cx + dx, y: cy - dyJ)

    let vPoke = barW * 0.92
    let dPoke = barW * 0.92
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

    drawGlassBar(ctx: ctx, from: leftBot,   to: leftTop,   width: barW, alphaTop: 0.78, alphaBot: 0.64)
    drawGlassBar(ctx: ctx, from: rightBot,  to: rightTop,  width: barW, alphaTop: 0.78, alphaBot: 0.64)
    drawGlassBar(ctx: ctx, from: diagStart, to: diagEnd,   width: barW, alphaTop: 0.82, alphaBot: 0.68)

    ctx.restoreGState()
    NSGraphicsContext.restoreGraphicsState()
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
