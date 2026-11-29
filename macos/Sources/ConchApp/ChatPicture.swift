import AppKit
import ConchKit
import SwiftUI

/// Pictures attached to a chat's messages, read once from this Mac's disk
/// and kept: a message is drawn again at every change to the chat.
@MainActor
enum ChatPicture {
    private static var cache: [String: NSImage] = [:]
    private static var missing: Set<String> = []

    /// The picture at path, or nil when it is not one or is gone.
    static func image(_ path: String) -> NSImage? {
        if let i = cache[path] { return i }
        if missing.contains(path) { return nil }
        guard let i = NSImage(contentsOfFile: path), i.size.width > 0, i.size.height > 0 else {
            missing.insert(path)
            return nil
        }
        if cache.count > 200 { cache.removeAll() }
        cache[path] = i
        return i
    }
}

/// A picture on its message, small; a click shows it whole.
struct ChatPictureThumb: View {
    @Environment(\.conchTheme) private var look
    let path: String
    let height: CGFloat
    @State private var open = false

    var body: some View {
        let _ = look
        if let img = ChatPicture.image(path) {
            Button { open = true } label: {
                Image(nsImage: img).resizable().interpolation(.high).aspectRatio(contentMode: .fit)
                    .frame(maxWidth: height * 2.2, maxHeight: height)
                    .clipShape(RoundedRectangle(cornerRadius: height > 40 ? 8 : 4))
                    .overlay(RoundedRectangle(cornerRadius: height > 40 ? 8 : 4).stroke(Theme.line))
            }
            .buttonStyle(.plain)
            .help((path as NSString).lastPathComponent + " — click to see it whole")
            .sheet(isPresented: $open) { ChatPictureSheet(path: path, image: img) { open = false } }
        }
    }
}

/// A picture whole, as large as the window allows.
struct ChatPictureSheet: View {
    @Environment(\.conchTheme) private var look
    let path: String
    let image: NSImage
    let close: () -> Void

    var body: some View {
        let _ = look
        VStack(spacing: 10) {
            HStack {
                Text((path as NSString).lastPathComponent).font(.ui(size: 13)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.middle)
                Text("\(Int(image.size.width)) × \(Int(image.size.height))").font(.ui(size: 12).monospacedDigit()).foregroundStyle(Theme.muted)
                Spacer()
                Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)]) }
                Button("Close") { close() }.keyboardShortcut(.cancelAction)
            }
            Image(nsImage: image).resizable().interpolation(.high).aspectRatio(contentMode: .fit)
                .frame(maxWidth: min(image.size.width, 1400), maxHeight: min(image.size.height, 900))
        }
        .padding(16)
        .frame(minWidth: 360, minHeight: 240)
        .background(Theme.window)
        .noFocusRings()
    }
}
