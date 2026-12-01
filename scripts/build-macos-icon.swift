#!/usr/bin/env swift
// Render the same code-native NexoDesk monogram as build-desktop-icon.ps1.
// Run on macOS: xcrun swift scripts/build-macos-icon.swift <output AppIcon.icns>
import AppKit
import Darwin
import Foundation

enum IconError: Error {
    case invalidArguments
    case bitmapCreation(Int)
    case pngEncoding(Int)
    case iconutilFailure(Int32)
}

func renderPNG(size: Int) throws -> Data {
    guard let bitmap = NSBitmapImageRep(
        bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true,
        isPlanar: false, colorSpaceName: .deviceRGB,
        bytesPerRow: size * 4, bitsPerPixel: 32
    ), let graphics = NSGraphicsContext(bitmapImageRep: bitmap) else {
        throw IconError.bitmapCreation(size)
    }
    let context = graphics.cgContext
    context.clear(CGRect(x: 0, y: 0, width: CGFloat(size), height: CGFloat(size)))
    context.setShouldAntialias(true)
    context.translateBy(x: 0, y: CGFloat(size))
    context.scaleBy(x: CGFloat(size) / 256, y: -CGFloat(size) / 256)
    context.setFillColor(CGColor(red: 49.0 / 255, green: 91.0 / 255,
                                blue: 234.0 / 255, alpha: 1))
    let background = CGPath(roundedRect: CGRect(x: 4, y: 4, width: 248, height: 248),
                            cornerWidth: 48, cornerHeight: 48, transform: nil)
    context.addPath(background)
    context.fillPath()

    let points: [CGPoint] = [
        CGPoint(x: 58, y: 188), CGPoint(x: 58, y: 68),
        CGPoint(x: 89, y: 68), CGPoint(x: 166, y: 149),
        CGPoint(x: 166, y: 68), CGPoint(x: 198, y: 68),
        CGPoint(x: 198, y: 188), CGPoint(x: 167, y: 188),
        CGPoint(x: 90, y: 107), CGPoint(x: 90, y: 188),
    ]
    context.setFillColor(CGColor(gray: 1, alpha: 1))
    context.addLines(between: points)
    context.closePath()
    context.fillPath()
    guard let data = bitmap.representation(using: .png, properties: [:]) else {
        throw IconError.pngEncoding(size)
    }
    return data
}

func buildIcon() throws {
    guard CommandLine.arguments.count == 2 else {
        throw IconError.invalidArguments
    }
    let destination = URL(fileURLWithPath: CommandLine.arguments[1])
    let files = FileManager.default
    try files.createDirectory(at: destination.deletingLastPathComponent(),
                              withIntermediateDirectories: true)
    let iconset = files.temporaryDirectory.appendingPathComponent(
        "nexodesk-icon-\(UUID().uuidString).iconset", isDirectory: true)
    try files.createDirectory(at: iconset, withIntermediateDirectories: false)
    defer { try? files.removeItem(at: iconset) }

    var rendered: [Int: Data] = [:]
    for size in [16, 32, 128, 256, 512] {
        for scale in [1, 2] {
            let pixels = size * scale
            if rendered[pixels] == nil {
                rendered[pixels] = try renderPNG(size: pixels)
            }
            let suffix = scale == 2 ? "@2x" : ""
            let target = iconset.appendingPathComponent("icon_\(size)x\(size)\(suffix).png")
            guard let png = rendered[pixels] else { throw IconError.pngEncoding(pixels) }
            try png.write(to: target)
        }
    }
    let iconutil = Process()
    iconutil.executableURL = URL(fileURLWithPath: "/usr/bin/iconutil")
    iconutil.arguments = ["-c", "icns", iconset.path, "-o", destination.path]
    try iconutil.run()
    iconutil.waitUntilExit()
    guard iconutil.terminationStatus == 0 else {
        throw IconError.iconutilFailure(iconutil.terminationStatus)
    }
    print("Rendered NexoDesk macOS icon (16–1024 pixels).")
}

do {
    try buildIcon()
} catch {
    let message = "Mac icon generation failed: \(error)\n"
    FileHandle.standardError.write(Data(message.utf8))
    exit(1)
}
