import AppKit
import AVKit
import ConchKit
import SwiftUI
import WebKit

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
            $0.online || ($0.kind == .image ? image($0.path) != nil : FileManager.default.fileExists(atPath: $0.path))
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
    /// The chat's machine is this Mac: its files can be shown. Links can
    /// whichever machine the chat is on.
    var local = true

    var body: some View {
        let _ = look
        let media = ChatPicture.media(item, cwd: cwd).filter { local || $0.online }
        if !media.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                let pictures = media.filter { $0.kind == .image }
                if !pictures.isEmpty {
                    HStack(alignment: .top, spacing: 8) {
                        ForEach(pictures.prefix(4), id: \.path) { m in ChatMediaView(media: m) }
                    }
                }
                ForEach(media.filter { $0.kind != .image }.prefix(6), id: \.path) { m in ChatMediaView(media: m) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

/// One thing a message names, shown as what it is.
struct ChatMediaView: View {
    let media: ChatMedia

    var body: some View {
        switch media.kind {
        case .image:
            if media.online, let u = URL(string: media.path) { ChatOnlinePicture(url: u) } else { ChatPictureThumb(path: media.path, height: 220) }
        case .video, .audio:
            ChatMediaPlayer(media: media)
        case .document:
            ChatMediaChip(media: media)
        case .unknown:
            ChatMediaProbe(media: media)
        }
    }
}

/// A file or a link that opens elsewhere: a PDF in its app or the browser.
struct ChatMediaChip: View {
    @Environment(\.conchTheme) private var look
    let media: ChatMedia
    var icon = "file-text"

    var body: some View {
        let _ = look
        Button {
            if media.online { if let u = URL(string: media.path) { NSWorkspace.shared.open(u) } } else { NSWorkspace.shared.open(URL(fileURLWithPath: media.path)) }
        } label: {
            HStack(spacing: 5) {
                LucideIcon(icon, color: Theme.text2, size: 12)
                Text(media.online ? (URL(string: media.path)?.host ?? media.path) + " · " + ((URL(string: media.path)?.lastPathComponent) ?? "") : (media.path as NSString).lastPathComponent)
                    .font(.ui(size: 12)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.middle)
            }
            .padding(.horizontal, 9).padding(.vertical, 4)
            .background(RoundedRectangle(cornerRadius: 7).fill(Theme.raise))
            .overlay(RoundedRectangle(cornerRadius: 7).stroke(Theme.line))
        }
        .buttonStyle(.plain)
        .frame(maxWidth: 420, alignment: .leading)
        .help("Open " + media.path)
    }
}

/// A picture on the web: loaded as it scrolls into view, whole on a click.
struct ChatOnlinePicture: View {
    @Environment(\.conchTheme) private var look
    let url: URL
    @State private var open = false

    var body: some View {
        let _ = look
        AsyncImage(url: url) { phase in
            switch phase {
            case .success(let img):
                Button { open = true } label: {
                    img.resizable().interpolation(.high).aspectRatio(contentMode: .fit)
                        .frame(maxWidth: 480, maxHeight: 220)
                        .clipShape(RoundedRectangle(cornerRadius: 8))
                        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
                }
                .buttonStyle(.plain).help(url.absoluteString + " — click to see it whole")
                .sheet(isPresented: $open) {
                    VStack(spacing: 10) {
                        HStack {
                            Text(url.host ?? url.absoluteString).font(.ui(size: 13)).foregroundStyle(Theme.text).lineLimit(1)
                            Spacer()
                            Button("Open in Browser") { NSWorkspace.shared.open(url) }
                            Button("Close") { open = false }.keyboardShortcut(.cancelAction)
                        }
                        img.resizable().interpolation(.high).aspectRatio(contentMode: .fit).frame(maxWidth: 1200, maxHeight: 800)
                    }
                    .padding(16).frame(minWidth: 360, minHeight: 240).background(Theme.window).noFocusRings()
                }
            case .failure:
                ChatMediaChip(media: ChatMedia(path: url.absoluteString, kind: .image, online: true), icon: "image")
            default:
                RoundedRectangle(cornerRadius: 8).fill(Theme.raise).frame(width: 220, height: 140)
                    .overlay(ProgressView().controlSize(.small))
            }
        }
    }
}

/// A link on a media host that does not say what it is: asked of its
/// server only when the person wants to see it, then shown as that.
struct ChatMediaProbe: View {
    @Environment(\.conchTheme) private var look
    let media: ChatMedia
    @State private var found: ChatMedia?
    @State private var asking = false
    @State private var notMedia = false

    var body: some View {
        let _ = look
        if let found {
            ChatMediaView(media: found)
        } else {
            HStack(spacing: 10) {
                Button { probe() } label: {
                    HStack(spacing: 5) {
                        if asking { ProgressView().controlSize(.mini) } else { LucideIcon("image", color: Theme.text2, size: 12) }
                        Text(notMedia ? "Not a picture or video" : "Show Media").font(.ui(size: 12)).foregroundStyle(Theme.text)
                        Text(URL(string: media.path)?.host ?? "").font(.ui(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
                    }
                    .padding(.horizontal, 9).padding(.vertical, 4)
                    .background(RoundedRectangle(cornerRadius: 7).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: 7).stroke(Theme.line))
                }
                .buttonStyle(.plain).disabled(asking || notMedia)
                .help("Ask " + (URL(string: media.path)?.host ?? "the server") + " what this link is, and show it here")
                Button("Open in Browser") { if let u = URL(string: media.path) { NSWorkspace.shared.open(u) } }
                    .buttonStyle(.link).font(.ui(size: 12))
            }
        }
    }

    func probe() {
        guard let u = URL(string: media.path) else { return }
        asking = true
        Task {
            var req = URLRequest(url: u)
            req.httpMethod = "HEAD"
            req.timeoutInterval = 10
            var kind: ChatMedia.Kind?
            if let (_, r) = try? await URLSession.shared.data(for: req) {
                kind = chatMediaKind(contentType: (r as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Type"))
            }
            await MainActor.run {
                asking = false
                if let kind { found = ChatMedia(path: media.path, kind: kind, online: true) } else { notMedia = true }
            }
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

// MARK: - video and music

/// A video or a recording in the chat: a file on this Mac, a link to a
/// media file, or a video site's video. Nothing loads until Play — a chat
/// scrolled past plays and fetches nothing — and it can always go to the
/// browser or a media player of the person's choosing instead.
struct ChatMediaPlayer: View {
    @Environment(\.conchTheme) private var look
    let media: ChatMedia
    @State private var playing = false
    /// Started by the test drive (CONCH_CHAT_DRIVE), which cannot click.
    @MainActor static var drivePlay: Set<String> = []

    var url: URL? { media.online ? URL(string: media.path) : URL(fileURLWithPath: media.path) }
    var name: String {
        if media.embed != nil { return media.path.contains("vimeo") ? "Vimeo video" : "YouTube video" }
        return (URL(string: media.path)?.lastPathComponent).flatMap { $0.isEmpty ? nil : $0 } ?? (media.path as NSString).lastPathComponent
    }

    var body: some View {
        let _ = look
        VStack(alignment: .leading, spacing: 6) {
            if media.kind == .audio {
                HStack(spacing: 10) {
                    if playing, let url {
                        AVPlayerBox(url: url, audio: true).frame(height: 44)
                    } else {
                        Button { playing = true } label: {
                            HStack(spacing: 8) {
                                Image(systemName: "play.circle.fill").font(.system(size: 24)).foregroundStyle(Theme.accent)
                                LucideIcon("music", color: Theme.text2, size: 12)
                                Text(name).font(.ui(size: 12.5)).foregroundStyle(Theme.text).lineLimit(1)
                                Spacer(minLength: 0)
                            }
                        }
                        .buttonStyle(.plain).help("Play it here")
                    }
                }
                .padding(.horizontal, 10).padding(.vertical, 6)
                .frame(maxWidth: 420)
                .background(RoundedRectangle(cornerRadius: 9).fill(Theme.raise))
                .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
            } else {
                ZStack {
                    if playing {
                        if let e = media.embed, let u = URL(string: e) {
                            EmbedPlayer(url: u)
                        } else if let url {
                            AVPlayerBox(url: url, audio: false)
                        }
                    } else {
                        RoundedRectangle(cornerRadius: 9).fill(Color.black.opacity(0.85))
                        Button { playing = true } label: {
                            VStack(spacing: 8) {
                                Image(systemName: "play.circle.fill").font(.system(size: 44)).foregroundStyle(.white.opacity(0.92))
                                Text(name).font(.ui(size: 12)).foregroundStyle(.white.opacity(0.8)).lineLimit(1).padding(.horizontal, 12)
                            }
                            .frame(maxWidth: .infinity, maxHeight: .infinity)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain).help("Play it here")
                    }
                }
                .frame(width: 480, height: 270)
                .clipShape(RoundedRectangle(cornerRadius: 9))
                .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
            }
            HStack(spacing: 12) {
                if media.online {
                    Button("Open in Browser") { if let url { NSWorkspace.shared.open(url) } }
                        .buttonStyle(.link).font(.ui(size: 12))
                }
                let apps = mediaApps()
                if !apps.isEmpty {
                    Menu {
                        ForEach(apps, id: \.self) { app in
                            Button(FileManager.default.displayName(atPath: app.path).replacingOccurrences(of: ".app", with: "")) { open(with: app) }
                        }
                    } label: { Text("Open In").font(.ui(size: 12)) }
                        .menuStyle(.borderlessButton).fixedSize()
                        .help("Play it in a media player on this Mac")
                }
                if !media.online {
                    Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: media.path)]) }
                        .buttonStyle(.link).font(.ui(size: 12))
                }
            }
        }
        .onAppear { if Self.drivePlay.contains(media.path) { playing = true } }
    }

    /// The apps that can play it: for a file, those macOS says open its
    /// kind; for a link, the media players installed that take one.
    func mediaApps() -> [URL] {
        if !media.online { return Array(NSWorkspace.shared.urlsForApplications(toOpen: URL(fileURLWithPath: media.path)).prefix(8)) }
        guard media.embed == nil else { return [] } // a video site's page plays in a browser
        return ["com.colliderli.iina", "org.videolan.vlc", "com.apple.QuickTimePlayerX", "com.apple.Music"]
            .compactMap { NSWorkspace.shared.urlForApplication(withBundleIdentifier: $0) }
    }

    func open(with app: URL) {
        guard let url else { return }
        NSWorkspace.shared.open([url], withApplicationAt: app, configuration: NSWorkspace.OpenConfiguration())
    }
}

/// AVKit's player, its own controls: a frame for a video, a bar for sound.
struct AVPlayerBox: NSViewRepresentable {
    let url: URL
    let audio: Bool

    final class Weak { weak var p: AVPlayer?; init(_ p: AVPlayer) { self.p = p } }
    /// The players on screen, for the test drive to ask how they are.
    @MainActor static var live: [Weak] = []

    func makeNSView(context: Context) -> AVPlayerView {
        let v = AVPlayerView()
        v.controlsStyle = audio ? .inline : .floating
        v.showsFullScreenToggleButton = !audio
        let p = AVPlayer(url: url)
        v.player = p
        p.play()
        Self.live.append(Weak(p))
        return v
    }

    func updateNSView(_ v: AVPlayerView, context: Context) {}

    static func dismantleNSView(_ v: AVPlayerView, coordinator: ()) {
        v.player?.pause() // scrolled away or closed: it stops
        v.player = nil
    }
}

/// A video site's own player, in a page of its own.
struct EmbedPlayer: NSViewRepresentable {
    let url: URL

    func makeNSView(context: Context) -> WKWebView {
        let c = WKWebViewConfiguration()
        c.mediaTypesRequiringUserActionForPlayback = []
        let w = WKWebView(frame: .zero, configuration: c)
        // In a page with an origin of its own: YouTube's player refuses to
        // play loaded bare, with no page or referrer (error 153).
        let src = url.absoluteString.replacingOccurrences(of: "\"", with: "%22")
        let page = """
        <!doctype html><meta name="referrer" content="strict-origin-when-cross-origin">
        <style>html,body{margin:0;height:100%;background:#000}iframe{border:0;width:100%;height:100%}</style>
        <iframe src="\(src)" allow="autoplay; encrypted-media; picture-in-picture; fullscreen" allowfullscreen
          referrerpolicy="strict-origin-when-cross-origin"></iframe>
        """
        w.loadHTMLString(page, baseURL: URL(string: "https://localhost/"))
        return w
    }

    func updateNSView(_ w: WKWebView, context: Context) {}

    static func dismantleNSView(_ w: WKWebView, coordinator: ()) {
        w.loadHTMLString("", baseURL: nil) // stop the sound with the view
    }
}
