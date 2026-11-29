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

extension ChatPicture {
    private static var named: [String: [ChatMedia]] = [:]

    /// The media a reply names that are on this disk, worked out once for
    /// each version of the reply.
    static func media(_ it: ChatItem, cwd: String?) -> [ChatMedia] {
        let key = "\(it.id)#\(it.ver)#\(cwd ?? "")"
        if let m = named[key] { return m }
        let found = chatMedia(in: it.text ?? "", cwd: cwd, home: NSHomeDirectory()).filter {
            $0.kind == .image ? image($0.path) != nil : FileManager.default.fileExists(atPath: $0.path)
        }
        if named.count > 500 { named.removeAll() }
        named[key] = found
        return found
    }
}

/// The pictures a reply names, shown under it; its other media (a video,
/// a recording, a PDF) as chips that open in their app.
struct ChatReplyMedia: View {
    @Environment(\.conchTheme) private var look
    let item: ChatItem
    let cwd: String?

    var body: some View {
        let _ = look
        let media = ChatPicture.media(item, cwd: cwd)
        if !media.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                let pictures = media.filter { $0.kind == .image }
                if !pictures.isEmpty {
                    HStack(alignment: .top, spacing: 8) {
                        ForEach(pictures.prefix(4), id: \.path) { m in ChatPictureThumb(path: m.path, height: 220) }
                    }
                }
                let others = media.filter { $0.kind != .image }
                if !others.isEmpty {
                    HStack(spacing: 6) {
                        ForEach(others, id: \.path) { m in
                            Button { NSWorkspace.shared.open(URL(fileURLWithPath: m.path)) } label: {
                                HStack(spacing: 5) {
                                    LucideIcon(m.kind == .video ? "film" : m.kind == .audio ? "music" : "file-text", color: Theme.text2, size: 12)
                                    Text((m.path as NSString).lastPathComponent).font(.ui(size: 12)).foregroundStyle(Theme.text).lineLimit(1)
                                }
                                .padding(.horizontal, 9).padding(.vertical, 4)
                                .background(RoundedRectangle(cornerRadius: 7).fill(Theme.raise))
                                .overlay(RoundedRectangle(cornerRadius: 7).stroke(Theme.line))
                            }
                            .buttonStyle(.plain)
                            .help("Open " + m.path)
                        }
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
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
