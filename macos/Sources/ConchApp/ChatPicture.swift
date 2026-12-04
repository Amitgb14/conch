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

    /// Forgets what was read of path, for a file written again.
    static func forget(_ path: String) {
        cache.removeValue(forKey: path)
        missing.remove(path)
    }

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
    /// local false: the chat is on another machine, whose files cannot be
    /// looked for here — each is asked of it when shown (RemoteChatMedia).
    static func media(_ it: ChatItem, cwd: String?, local: Bool = true, home: String = NSHomeDirectory()) -> [ChatMedia] {
        let key = "\(it.id)#\(it.ver)#\(cwd ?? "")#\(local)"
        if let m = named[key] { return m }
        let found = chatMedia(in: it.text ?? "", cwd: cwd, home: home).filter {
            $0.online || !local || ($0.kind == .image ? image($0.path) != nil : FileManager.default.fileExists(atPath: $0.path))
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
    /// The chat's machine is this Mac: its files are read here. On another
    /// machine they are fetched through its conch (fetch), links as ever.
    var local = true
    var machine = "local"
    var fetch: ((String, @escaping (Int64, Int64) -> Void) async throws -> URL)?

    var body: some View {
        let _ = look
        let media = ChatPicture.media(item, cwd: cwd, local: local)
        if !media.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                let pictures = media.filter { $0.kind == .image }
                if !pictures.isEmpty {
                    HStack(alignment: .top, spacing: 8) {
                        ForEach(pictures.prefix(4), id: \.path) { m in one(m, gallery: pictures.map(\.path)) }
                    }
                }
                ForEach(media.filter { $0.kind != .image }.prefix(6), id: \.path) { m in one(m, gallery: []) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

extension ChatReplyMedia {
    @ViewBuilder
    func one(_ m: ChatMedia, gallery: [String]) -> some View {
        if !local, !m.online, let fetch {
            RemoteChatMedia(machine: machine, media: m, fetch: fetch)
        } else if local || m.online {
            ChatMediaView(media: m, gallery: gallery)
        }
    }
}

/// A file a chat on another machine names: fetched through that machine's
/// conch into this Mac's cache — a picture by itself, anything bigger when
/// asked — then shown as a file here is. Not there: nothing for a picture,
/// a line saying so for what was asked for.
struct RemoteChatMedia: View {
    @Environment(\.conchTheme) private var look
    let machine: String
    let media: ChatMedia
    let fetch: (String, @escaping (Int64, Int64) -> Void) async throws -> URL

    enum Stage: Equatable { case idle, fetching(Int64, Int64), here(String), missing(String) }
    @State private var stage = Stage.idle

    var name: String { (media.path as NSString).lastPathComponent }

    var body: some View {
        let _ = look
        Group {
            switch stage {
            case .here(let path):
                VStack(alignment: .leading, spacing: 3) {
                    ChatMediaView(media: ChatMedia(path: path, kind: media.kind), gallery: [path])
                    Text("from \(machine)").font(.chat(size: 11)).foregroundStyle(Theme.muted)
                        .help(media.path + " on " + machine + ", copied to this Mac to be shown")
                }
            case .fetching(let done, let total):
                fetchingRow(done, total)
            case .missing(let why):
                if chatRemoteFetch(media) == .asked {
                    Text("\(name): \(why)").font(.chat(size: 12)).foregroundStyle(Theme.muted)
                }
            case .idle where chatRemoteFetch(media) == .auto:
                // Drawn while it starts: a view that draws nothing runs no
                // task, and the fetch below would never begin.
                fetchingRow(0, 0)
            case .idle:
                if chatRemoteFetch(media) == .asked {
                    showHere
                }
            }
        }
        .task(id: media.path) {
            // A picture by itself; anything already fetched this run, as
            // it is cached and costs nothing to show.
            if case .idle = stage, chatRemoteFetch(media) == .auto || Store.fetchedMedia.contains(machine + "|" + media.path) { load() }
        }
        .onReceive(NotificationCenter.default.publisher(for: .conchRemoteMediaFetched)) { n in
            if case .idle = stage, n.object as? String == machine + "|" + media.path { load() }
        }
        .onAppear { if ChatMediaPlayer.drivePlay.remove(media.path) != nil { load() } }
    }

    func fetchingRow(_ done: Int64, _ total: Int64) -> some View {
        HStack(spacing: 8) {
            ProgressView(value: total > 0 ? Double(done) / Double(total) : nil).frame(width: 120)
            Text("\(name) from \(machine)\(total > 0 ? " · " + ByteCountFormatter.string(fromByteCount: total, countStyle: .file) : "")")
                .font(.chat(size: 12)).foregroundStyle(Theme.muted).lineLimit(1)
        }
        .padding(.horizontal, 10).padding(.vertical, 6)
        .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise))
    }

    var showHere: some View {
        Button { load() } label: {
            HStack(spacing: 6) {
                Image(systemName: "arrow.down.circle").foregroundStyle(Theme.accent)
                Text("Show Here").font(.chat(size: 12)).foregroundStyle(Theme.accent)
                Text("\(name) · on \(machine)").font(.chat(size: 12)).foregroundStyle(Theme.text2).lineLimit(1)
            }
            .padding(.horizontal, 10).padding(.vertical, 5)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raise))
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
        }
        .buttonStyle(.plain)
        .help("Copy \(media.path) from \(machine) to show it here")
    }

    func load() {
        stage = .fetching(0, 0)
        Task { @MainActor in
            do {
                let url = try await fetch(media.path) { done, total in
                    Task { @MainActor in if case .fetching = stage { stage = .fetching(done, total) } }
                }
                stage = .here(url.path)
            } catch {
                stage = .missing("not there to fetch (\(error.localizedDescription))")
            }
        }
    }
}

/// One thing a message names, shown as what it is.
struct ChatMediaView: View {
    let media: ChatMedia
    /// The pictures beside it, for the viewer's ← →.
    var gallery: [String] = []

    var body: some View {
        switch media.kind {
        case .image:
            if media.online, let u = URL(string: media.path) { ChatOnlinePicture(url: u, gallery: gallery) } else { ChatPictureThumb(path: media.path, height: 220, gallery: gallery) }
        case .video, .audio:
            ChatMediaPlayer(media: media)
        case .document:
            ChatMediaChip(media: media)
        case .unknown:
            ChatMediaProbe(media: media)
        case .page:
            ChatPageView(path: media.path)
        case .table:
            ChatTableView(path: media.path)
        case .office:
            ChatQuickLook(path: media.path)
        case .json:
            ChatJSONView(path: media.path)
        case .database:
            ChatDatabaseView(path: media.path)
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
                    .font(.chat(size: 12)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.middle)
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
    var gallery: [String] = []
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
                .buttonStyle(.plain).help(url.absoluteString + " — click to zoom")
                .sheet(isPresented: $open) {
                    ChatMediaViewer(sources: gallery.contains(url.absoluteString) ? gallery : [url.absoluteString],
                                    at: gallery.firstIndex(of: url.absoluteString) ?? 0) { open = false }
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
                        Text(notMedia ? "Not a picture or video" : "Show Media").font(.chat(size: 12)).foregroundStyle(Theme.text)
                        Text(URL(string: media.path)?.host ?? "").font(.chat(size: 11.5)).foregroundStyle(Theme.muted).lineLimit(1)
                    }
                    .padding(.horizontal, 9).padding(.vertical, 4)
                    .background(RoundedRectangle(cornerRadius: 7).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: 7).stroke(Theme.line))
                }
                .buttonStyle(.plain).disabled(asking || notMedia)
                .help("Ask " + (URL(string: media.path)?.host ?? "the server") + " what this link is, and show it here")
                Button("Open in Browser") { if let u = URL(string: media.path) { NSWorkspace.shared.open(u) } }
                    .buttonStyle(.link).font(.chat(size: 12))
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
    var gallery: [String] = []
    @State private var open = false
    @State private var hover = false

    var body: some View {
        let _ = look
        if let img = ChatPicture.image(path) {
            Button { open = true } label: {
                Image(nsImage: img).resizable().interpolation(.high).aspectRatio(contentMode: .fit)
                    .frame(maxWidth: height * 2.2, maxHeight: height)
                    .clipShape(RoundedRectangle(cornerRadius: height > 40 ? 8 : 4))
                    .overlay(RoundedRectangle(cornerRadius: height > 40 ? 8 : 4).stroke(Theme.line))
                    .overlay(alignment: .topTrailing) {
                        if hover, height > 40 { ZoomBadge() }
                    }
            }
            .buttonStyle(.plain)
            .onHover { hover = $0 }
            .onAppear { if ChatMediaPlayer.drivePlay.remove(path) != nil { open = true } }
            .help((path as NSString).lastPathComponent + " — click to zoom")
            .sheet(isPresented: $open) {
                ChatMediaViewer(sources: gallery.contains(path) ? gallery : [path], at: (gallery.firstIndex(of: path) ?? 0)) { open = false }
            }
        }
    }
}

/// The corner mark a picture shows under the pointer: it opens to zoom.
struct ZoomBadge: View {
    var body: some View {
        Image(systemName: "arrow.up.left.and.arrow.down.right")
            .font(.system(size: 11, weight: .semibold)).foregroundStyle(.white)
            .padding(6).background(Circle().fill(Color.black.opacity(0.55)))
            .padding(6)
    }
}

/// Pictures read from the web once, for the viewer: AsyncImage gives a
/// view, and zooming, copying and saving need the image.
extension ChatPicture {
    private static var remote: [URL: NSImage] = [:]

    static func load(_ source: String) async -> NSImage? {
        guard source.hasPrefix("http://") || source.hasPrefix("https://"), let u = URL(string: source) else { return image(source) }
        if let i = remote[u] { return i }
        guard let (data, _) = try? await URLSession.shared.data(from: u), let i = NSImage(data: data) else { return nil }
        if remote.count > 50 { remote.removeAll() }
        remote[u] = i
        return i
    }
}

/// Pictures whole: pinch, ⌘+ ⌘− or the buttons to zoom, drag or scroll to
/// move about, double-click for fit and 100%; ← → through the others in
/// the message; Copy, Save As and Open In.
struct ChatMediaViewer: View {
    @Environment(\.conchTheme) private var look
    let sources: [String]
    @State var at: Int
    let close: () -> Void
    @State private var image: NSImage?
    @State private var failed = false
    @StateObject private var zoom = ZoomControl()

    init(sources: [String], at: Int, close: @escaping () -> Void) {
        self.sources = sources
        _at = State(initialValue: min(max(at, 0), max(sources.count - 1, 0)))
        self.close = close
    }

    var source: String { sources.indices.contains(at) ? sources[at] : "" }
    var online: Bool { source.hasPrefix("http") }
    var name: String { online ? (URL(string: source)?.host ?? source) : (source as NSString).lastPathComponent }

    var body: some View {
        let _ = look
        VStack(spacing: 0) {
            HStack(spacing: 10) {
                Text(name).font(.chat(size: 13)).foregroundStyle(Theme.text).lineLimit(1).truncationMode(.middle)
                if let i = image {
                    Text("\(Int(i.size.width)) × \(Int(i.size.height))").font(.chat(size: 12).monospacedDigit()).foregroundStyle(Theme.muted)
                }
                if sources.count > 1 {
                    Text("\(at + 1) of \(sources.count)").font(.chat(size: 12).monospacedDigit()).foregroundStyle(Theme.muted)
                }
                Spacer()
                Button { zoom.out() } label: { Image(systemName: "minus.magnifyingglass") }.help("Zoom Out (⌘−)").keyboardShortcut("-", modifiers: .command)
                Button(ChatZoom.label(zoom.scale)) { zoom.toggle() }.font(.chat(size: 12).monospacedDigit()).frame(minWidth: 54).help("Fit or 100% (⌘0, or double-click)").keyboardShortcut("0", modifiers: .command)
                Button { zoom.in() } label: { Image(systemName: "plus.magnifyingglass") }.help("Zoom In (⌘+)").keyboardShortcut("=", modifiers: .command)
                Divider().frame(height: 16)
                Button("Copy") { if let i = image { NSPasteboard.general.clearContents(); NSPasteboard.general.writeObjects([i]) } }
                    .disabled(image == nil).keyboardShortcut("c", modifiers: .command)
                Button("Save As…") { saveAs() }.disabled(image == nil)
                Menu("Open In") {
                    if online { Button("Browser") { if let u = URL(string: source) { NSWorkspace.shared.open(u) } } }
                    ForEach(apps(), id: \.self) { app in
                        Button(FileManager.default.displayName(atPath: app.path).replacingOccurrences(of: ".app", with: "")) { openIn(app) }
                    }
                    if !online { Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: source)]) } }
                }
                .fixedSize()
                Button("Close") { close() }.keyboardShortcut(.cancelAction)
            }
            .padding(12)
            Divider()
            ZStack {
                Color.black.opacity(0.92)
                if let i = image {
                    ZoomingImage(image: i, zoom: zoom)
                } else if failed {
                    Text("The picture could not be loaded").font(.chat(size: 13)).foregroundStyle(.white.opacity(0.7))
                } else {
                    ProgressView().controlSize(.small)
                }
                if sources.count > 1 {
                    HStack {
                        arrow("chevron.left", by: -1).keyboardShortcut(.leftArrow, modifiers: [])
                        Spacer()
                        arrow("chevron.right", by: 1).keyboardShortcut(.rightArrow, modifiers: [])
                    }
                    .padding(.horizontal, 12)
                }
            }
        }
        .frame(minWidth: 720, idealWidth: 1100, minHeight: 480, idealHeight: 760)
        .background(Theme.window)
        .noFocusRings()
        .task(id: at) {
            image = nil
            failed = false
            image = await ChatPicture.load(source)
            failed = image == nil
        }
    }

    func arrow(_ icon: String, by d: Int) -> some View {
        Button { at = (at + d + sources.count) % sources.count } label: {
            Image(systemName: icon).font(.system(size: 16, weight: .semibold)).foregroundStyle(.white)
                .frame(width: 34, height: 34).background(Circle().fill(Color.black.opacity(0.5)))
        }
        .buttonStyle(.plain).help(d < 0 ? "The one before (←)" : "The next (→)")
    }

    func apps() -> [URL] {
        let probe = online ? URL(fileURLWithPath: "/System/Library/CoreServices/CoreTypes.bundle/Contents/Resources/public.png") : URL(fileURLWithPath: source)
        let found = NSWorkspace.shared.urlsForApplications(toOpen: online ? URL(fileURLWithPath: NSTemporaryDirectory() + "x.png") : probe)
        return Array(found.prefix(8))
    }

    /// A file to hand another app: the picture's own, or one written for it.
    func fileForApps() -> URL? {
        if !online { return URL(fileURLWithPath: source) }
        guard let i = image, let tiff = i.tiffRepresentation, let rep = NSBitmapImageRep(data: tiff),
              let png = rep.representation(using: .png, properties: [:]) else { return nil }
        let u = URL(fileURLWithPath: NSTemporaryDirectory()).appendingPathComponent("conch-picture-\(abs(source.hashValue)).png")
        try? png.write(to: u)
        return u
    }

    func openIn(_ app: URL) {
        guard let f = fileForApps() else { return }
        NSWorkspace.shared.open([f], withApplicationAt: app, configuration: NSWorkspace.OpenConfiguration())
    }

    func saveAs() {
        let panel = NSSavePanel()
        panel.nameFieldStringValue = online ? "picture.png" : (source as NSString).lastPathComponent
        guard panel.runModal() == .OK, let to = panel.url else { return }
        if !online {
            try? FileManager.default.removeItem(at: to)
            try? FileManager.default.copyItem(at: URL(fileURLWithPath: source), to: to)
        } else if let f = fileForApps() {
            try? FileManager.default.removeItem(at: to)
            try? FileManager.default.copyItem(at: f, to: to)
        }
    }
}

/// What the viewer's buttons ask of the scroll view that zooms.
@MainActor
final class ZoomControl: ObservableObject {
    @Published var scale: Double = 1
    weak var scroll: NSScrollView? { didSet { if scroll != nil { Self.current = self } } }
    /// The viewer open now, for the test drive.
    static weak var current: ZoomControl?
    var fitScale: Double = 1

    func set(_ z: Double) {
        guard let s = scroll else { return }
        let c = NSPoint(x: s.contentView.bounds.midX, y: s.contentView.bounds.midY)
        s.setMagnification(CGFloat(ChatZoom.clamp(z)), centeredAt: c)
        scale = Double(s.magnification)
    }
    func `in`() { set(ChatZoom.zoomIn(scale)) }
    func out() { set(ChatZoom.zoomOut(scale)) }
    /// Fit, or 100% when it fits already.
    func toggle() { set(abs(scale - fitScale) < 0.01 ? 1 : fitScale) }
}

/// The picture in AppKit's own magnifying scroll view: a trackpad's pinch
/// and two-finger scroll, a mouse's drag, smooth, and centred when small.
struct ZoomingImage: NSViewRepresentable {
    let image: NSImage
    @ObservedObject var zoom: ZoomControl

    final class Centering: NSClipView {
        override func constrainBoundsRect(_ proposed: NSRect) -> NSRect {
            var r = super.constrainBoundsRect(proposed)
            guard let doc = documentView else { return r }
            if r.width > doc.frame.width { r.origin.x = (doc.frame.width - r.width) / 2 }
            if r.height > doc.frame.height { r.origin.y = (doc.frame.height - r.height) / 2 }
            return r
        }
    }

    final class DragImage: NSImageView {
        var down: NSPoint?
        var onDouble: (() -> Void)?
        override func mouseDown(with e: NSEvent) {
            if e.clickCount == 2 { onDouble?(); return }
            down = e.locationInWindow
            NSCursor.closedHand.push()
        }
        override func mouseDragged(with e: NSEvent) {
            guard let d = down, let clip = enclosingScrollView?.contentView else { return }
            let p = e.locationInWindow
            let m = enclosingScrollView?.magnification ?? 1
            var o = clip.bounds.origin
            o.x -= (p.x - d.x) / m
            o.y -= (p.y - d.y) / m
            clip.scroll(to: o)
            enclosingScrollView?.reflectScrolledClipView(clip)
            down = p
        }
        override func mouseUp(with e: NSEvent) { if down != nil { NSCursor.pop() }; down = nil }
    }

    func makeNSView(context: Context) -> NSScrollView {
        let s = NSScrollView()
        s.contentView = Centering()
        s.hasVerticalScroller = true
        s.hasHorizontalScroller = true
        s.autohidesScrollers = true
        s.drawsBackground = false
        s.allowsMagnification = true
        s.minMagnification = CGFloat(ChatZoom.steps.first!)
        s.maxMagnification = CGFloat(ChatZoom.steps.last!)
        let v = DragImage()
        v.imageScaling = .scaleProportionallyUpOrDown
        s.documentView = v
        zoom.scroll = s
        NotificationCenter.default.addObserver(forName: NSScrollView.didEndLiveMagnifyNotification, object: s, queue: .main) { _ in
            MainActor.assumeIsolated { zoom.scale = Double(s.magnification) }
        }
        return s
    }

    func updateNSView(_ s: NSScrollView, context: Context) {
        guard let v = s.documentView as? DragImage, v.image !== image else { return }
        v.image = image
        v.frame = NSRect(origin: .zero, size: image.size)
        v.onDouble = { [weak zoom] in MainActor.assumeIsolated { zoom?.toggle() } }
        DispatchQueue.main.async {
            let fit = ChatZoom.fit(image: image.size, box: s.contentView.bounds.size == .zero ? s.frame.size : s.frame.size)
            zoom.fitScale = fit
            zoom.set(fit)
        }
    }
}

/// An interactive page a reply names — a chart as Plotly, Bokeh or Vega
/// save one — run here only when asked, since it is a program: hover,
/// zoom and pan the chart itself; larger in a sheet, or in the browser.
struct ChatPageView: View {
    @Environment(\.conchTheme) private var look
    let path: String
    @State private var shown = false
    @State private var large = false

    var body: some View {
        let _ = look
        let url = URL(fileURLWithPath: path)
        VStack(alignment: .leading, spacing: 6) {
            if shown {
                PageBox(url: url).frame(width: 640, height: 420)
                    .clipShape(RoundedRectangle(cornerRadius: 9))
                    .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
            } else {
                Button { shown = true } label: {
                    HStack(spacing: 10) {
                        Image(systemName: "chart.xyaxis.line").font(.system(size: 22)).foregroundStyle(Theme.accent)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(url.lastPathComponent).font(.chat(size: 13)).foregroundStyle(Theme.text)
                            Text("An interactive page — Show Here runs it in the chat").font(.chat(size: 11.5)).foregroundStyle(Theme.muted)
                        }
                        Spacer(minLength: 8)
                        Text("Show Here").font(.chat(size: 12)).foregroundStyle(Theme.accent)
                    }
                    .padding(12).frame(maxWidth: 520)
                    .background(RoundedRectangle(cornerRadius: 9).fill(Theme.raise))
                    .overlay(RoundedRectangle(cornerRadius: 9).stroke(Theme.line))
                }
                .buttonStyle(.plain)
            }
            HStack(spacing: 12) {
                if shown { Button("Larger") { large = true }.buttonStyle(.link).font(.chat(size: 12)) }
                Button("Open in Browser") { NSWorkspace.shared.open(url) }.buttonStyle(.link).font(.chat(size: 12))
                Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([url]) }.buttonStyle(.link).font(.chat(size: 12))
            }
        }
        .onAppear { if ChatMediaPlayer.drivePlay.remove(path) != nil { shown = true } }
        .sheet(isPresented: $large) {
            VStack(spacing: 0) {
                HStack {
                    Text(url.lastPathComponent).font(.chat(size: 13)).foregroundStyle(Theme.text)
                    Spacer()
                    Button("Open in Browser") { NSWorkspace.shared.open(url) }
                    Button("Close") { large = false }.keyboardShortcut(.cancelAction)
                }
                .padding(12)
                PageBox(url: url)
            }
            .frame(minWidth: 900, idealWidth: 1200, minHeight: 600, idealHeight: 820)
            .background(Theme.window).noFocusRings()
        }
    }
}

/// A page from this disk in a web view, reading only its own folder.
struct PageBox: NSViewRepresentable {
    let url: URL
    func makeNSView(context: Context) -> WKWebView {
        let w = WKWebView(frame: .zero, configuration: WKWebViewConfiguration())
        w.loadFileURL(url, allowingReadAccessTo: url.deletingLastPathComponent())
        return w
    }
    func updateNSView(_ w: WKWebView, context: Context) {}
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
    /// Started by the test drive (CONCH_CHAT_DRIVE), which cannot click:
    /// once each, since a row scrolled away and back appears again.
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
                                Text(name).font(.chat(size: 12.5)).foregroundStyle(Theme.text).lineLimit(1)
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
                                Text(name).font(.chat(size: 12)).foregroundStyle(.white.opacity(0.8)).lineLimit(1).padding(.horizontal, 12)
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
                        .buttonStyle(.link).font(.chat(size: 12))
                }
                let apps = mediaApps()
                if !apps.isEmpty {
                    Menu {
                        ForEach(apps, id: \.self) { app in
                            Button(FileManager.default.displayName(atPath: app.path).replacingOccurrences(of: ".app", with: "")) { open(with: app) }
                        }
                    } label: { Text("Open In").font(.chat(size: 12)) }
                        .menuStyle(.borderlessButton).fixedSize()
                        .help("Play it in a media player on this Mac")
                }
                if !media.online {
                    Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: media.path)]) }
                        .buttonStyle(.link).font(.chat(size: 12))
                }
            }
        }
        .onAppear { if Self.drivePlay.remove(media.path) != nil { playing = true } }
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
        v.allowsPictureInPicturePlayback = !audio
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
