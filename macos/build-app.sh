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

let outDir = CommandLine.arguments[1]

func renderIcon(size: Int) -> Data {
    let rep = NSBitmapImageRep(
        bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0
    )!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)

    let s = CGFloat(size)
    let rect = NSRect(x: 0, y: 0, width: s, height: s)
    let pad = s * 0.08
    let card = rect.insetBy(dx: pad, dy: pad)
    let radius = s * 0.22

    // Dark sleek rounded icon background
    let path = NSBezierPath(roundedRect: card, xRadius: radius, yRadius: radius)
    let grad = NSGradient(colors: [
        NSColor(red: 0.14, green: 0.17, blue: 0.24, alpha: 1),
        NSColor(red: 0.07, green: 0.09, blue: 0.13, alpha: 1),
    ])!
    grad.draw(in: path, angle: -90)

    NSColor.white.withAlphaComponent(0.14).setStroke()
    path.lineWidth = max(1, s * 0.018)
    path.stroke()

    // Crisp minimalist "nai" monospace label + live green dot
    let font = NSFont.monospacedSystemFont(ofSize: s * 0.30, weight: .bold)
    let attrs: [NSAttributedString.Key: Any] = [
        .font: font,
        .foregroundColor: NSColor.white,
    ]
    let str = NSAttributedString(string: "nai", attributes: attrs)
    let ts = str.size()
    str.draw(at: NSPoint(x: (s - ts.width) / 2, y: (s - ts.height) / 2 - s * 0.02))

    // Tiny green status indicator dot top-right
    let dotR = s * 0.055
    let dotRect = NSRect(x: card.maxX - s * 0.18, y: card.maxY - s * 0.18, width: dotR * 2, height: dotR * 2)
    NSColor(red: 0.18, green: 0.85, blue: 0.45, alpha: 1).setFill()
    NSBezierPath(ovalIn: dotRect).fill()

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
