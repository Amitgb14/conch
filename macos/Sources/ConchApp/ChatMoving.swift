import AppKit
import ConchKit
import SwiftUI

// While a chat changes agents (#428, the mock's screens 10–11): a
// character carries the conversation from the old agent's shell to the
// new one's above the real steps. Drawn here, smooth or in blocks
// (Pixel: the same scene drawn a fifth of the size and scaled up without
// smoothing, so any character comes out in pixels), still for Reduce
// Motion. Chosen in Settings → Mac App.

enum ChatMoveLook {
    static let styleKey = "chatSwitchStyle" // "smooth" or "pixel"
    static let characterKey = "chatSwitchCharacter" // a ChatCharacter, or "surprise"
}

/// The scene: two shells, the sea floor, and the character on its way.
struct MoveScene: View {
    let character: ChatCharacter
    let from: Color
    let to: Color
    var pixel = false
    var still = false
    /// The cycle, so a card can show the scene at a moment of its own.
    var period: Double = 6

    var body: some View {
        GeometryReader { geo in
            if still {
                draw(size: geo.size, t: 0.5)
            } else if pixel {
                TimelineView(.periodic(from: .now, by: 1.0 / 10)) { ctx in
                    pixels(size: geo.size, t: phase(ctx.date))
                }
            } else {
                TimelineView(.animation) { ctx in
                    draw(size: geo.size, t: phase(ctx.date))
                }
            }
        }
        .clipShape(RoundedRectangle(cornerRadius: pixel ? 0 : 10))
        .accessibilityLabel("\(character.title) carrying the conversation across")
    }

    func phase(_ d: Date) -> Double {
        d.timeIntervalSinceReferenceDate.truncatingRemainder(dividingBy: period) / period
    }

    /// The scene drawn small and blown up, each point a block.
    @MainActor
    func pixels(size: CGSize, t: Double) -> some View {
        let k: CGFloat = 5
        let small = CGSize(width: max(size.width / k, 1), height: max(size.height / k, 1))
        let r = ImageRenderer(content: draw(size: small, t: t).frame(width: small.width, height: small.height))
        r.scale = 1
        return Group {
            if let img = r.cgImage, let big = blocks(img, k: Int(k)) {
                Image(decorative: big, scale: 1).resizable().frame(width: size.width, height: size.height)
            }
        }
    }

    /// The small image made k times bigger, each pixel a k×k block: scaled
    /// here, nearest neighbour, so nothing later can smooth it.
    func blocks(_ img: CGImage, k: Int) -> CGImage? {
        let w = img.width * k, h = img.height * k
        guard let ctx = CGContext(data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: 0,
                                  space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else { return nil }
        ctx.interpolationQuality = .none
        ctx.draw(img, in: CGRect(x: 0, y: 0, width: w, height: h))
        return ctx.makeImage()
    }

    func draw(size: CGSize, t: Double) -> some View {
        Canvas { g, sz in
            let w = sz.width, h = sz.height
            let u = h / 150 // the scene's unit: designed 150 high
            let floor = h - 26 * u
            // Sea and floor.
            g.fill(Path(CGRect(origin: .zero, size: sz)), with: .linearGradient(Gradient(colors: [Color(red: 0.08, green: 0.1, blue: 0.14), Color(red: 0.1, green: 0.12, blue: 0.14)]), startPoint: .zero, endPoint: CGPoint(x: 0, y: h)))
            g.fill(Path(CGRect(x: 0, y: floor, width: w, height: h - floor)), with: .color(Color(red: 0.13, green: 0.12, blue: 0.1)))
            // Bubbles.
            for (i, x) in [0.3, 0.55, 0.75].enumerated() {
                let b = (t * 2.3 + Double(i) * 0.33).truncatingRemainder(dividingBy: 1)
                let y = floor - 10 * u - CGFloat(b) * 70 * u
                g.opacity = 0.8 * (1 - b)
                g.stroke(Path(ellipseIn: CGRect(x: w * x, y: y, width: 6 * u, height: 6 * u)), with: .color(Color(red: 0.3, green: 0.42, blue: 0.56)), lineWidth: max(u, 1))
            }
            g.opacity = 1
            // The way across: still, then on its way, then there.
            let p = ease(min(max((t - 0.08) / 0.8, 0), 1))
            let start = w * 0.17, end = w * 0.83 - 70 * u
            let x = start + (end - start) * p
            if character != .snail {
                shell(&g, x: w * 0.03, y: floor, u: u, color: from, flip: false, lit: 1 - 0.65 * p)
                shell(&g, x: w * 0.97 - 64 * u, y: floor, u: u, color: to, flip: true, lit: 0.35 + 0.65 * (p > 0.9 ? 1 : 0))
            }
            let wob = sin(t * period * 2 * .pi / 0.38)
            switch character {
            case .crab: crab(&g, x: x, y: floor, u: u, wob: wob)
            case .octopus: octopus(&g, x: x, y: floor - 24 * u, u: u, wob: sin(t * period * 2 * .pi / 1.4))
            case .turtle: turtle(&g, x: x, y: floor, u: u, wob: sin(t * period * 2 * .pi / 0.7))
            case .pufferfish: puffer(&g, x: x, y: floor - 30 * u, u: u, t: t, wob: sin(t * period * 2 * .pi / 1.4))
            case .snail: snail(&g, x: x, y: floor, u: u, p: p, wob: sin(t * period * 2 * .pi / 0.7))
            case .bot: bot(&g, x: x, y: floor, u: u, t: t, wob: wob)
            }
        }
    }

    func ease(_ x: Double) -> Double { x < 0.5 ? 2 * x * x : 1 - pow(-2 * x + 2, 2) / 2 }

    // MARK: the pieces

    func shell(_ g: inout GraphicsContext, x: CGFloat, y: CGFloat, u: CGFloat, color: Color, flip: Bool, lit: Double) {
        var p = Path()
        if flip {
            p.move(to: CGPoint(x: x + 58 * u, y: y))
            p.addCurve(to: CGPoint(x: x + 26 * u, y: y - 40 * u), control1: CGPoint(x: x + 58 * u, y: y - 26 * u), control2: CGPoint(x: x + 42 * u, y: y - 40 * u))
            p.addCurve(to: CGPoint(x: x + 4 * u, y: y - 18 * u), control1: CGPoint(x: x + 12 * u, y: y - 40 * u), control2: CGPoint(x: x + 4 * u, y: y - 30 * u))
            p.addCurve(to: CGPoint(x: x + 24 * u, y: y), control1: CGPoint(x: x + 4 * u, y: y - 6 * u), control2: CGPoint(x: x + 14 * u, y: y))
        } else {
            p.move(to: CGPoint(x: x + 6 * u, y: y))
            p.addCurve(to: CGPoint(x: x + 38 * u, y: y - 40 * u), control1: CGPoint(x: x + 6 * u, y: y - 26 * u), control2: CGPoint(x: x + 22 * u, y: y - 40 * u))
            p.addCurve(to: CGPoint(x: x + 60 * u, y: y - 18 * u), control1: CGPoint(x: x + 52 * u, y: y - 40 * u), control2: CGPoint(x: x + 60 * u, y: y - 30 * u))
            p.addCurve(to: CGPoint(x: x + 40 * u, y: y), control1: CGPoint(x: x + 60 * u, y: y - 6 * u), control2: CGPoint(x: x + 50 * u, y: y))
        }
        p.closeSubpath()
        g.opacity = lit
        g.fill(p, with: .color(color.opacity(0.25)))
        g.stroke(p, with: .color(color), lineWidth: max(2 * u, 1))
        var s = Path()
        let cx = flip ? x + 26 * u : x + 38 * u
        s.move(to: CGPoint(x: cx, y: y - 40 * u))
        s.addQuadCurve(to: CGPoint(x: cx + (flip ? -2 : 2) * u, y: y), control: CGPoint(x: cx + (flip ? 10 : -10) * u, y: y - 20 * u))
        g.stroke(s, with: .color(color.opacity(0.7)), lineWidth: max(1.5 * u, 1))
        g.opacity = 1
    }

    func scroll(_ g: inout GraphicsContext, _ r: CGRect, u: CGFloat) {
        g.fill(Path(roundedRect: r, cornerRadius: 2 * u), with: .color(Color(red: 0.91, green: 0.89, blue: 0.82)))
        for i in 0..<3 {
            let y = r.minY + r.height * CGFloat(i + 1) / 4
            g.fill(Path(CGRect(x: r.minX + 4 * u, y: y - u / 2, width: r.width * (i == 1 ? 0.5 : 0.75), height: max(u, 1))), with: .color(Color(red: 0.55, green: 0.52, blue: 0.46)))
        }
    }

    func eye(_ g: inout GraphicsContext, _ c: CGPoint, r: CGFloat) {
        g.fill(Path(ellipseIn: CGRect(x: c.x - r, y: c.y - r, width: 2 * r, height: 2 * r)), with: .color(Color(red: 0.95, green: 0.91, blue: 0.86)))
        g.fill(Path(ellipseIn: CGRect(x: c.x - r / 2, y: c.y - r / 2, width: r, height: r)), with: .color(Color(red: 0.09, green: 0.1, blue: 0.11)))
    }

    func crab(_ g: inout GraphicsContext, x: CGFloat, y: CGFloat, u: CGFloat, wob: Double) {
        let orange = Color(red: 0.91, green: 0.51, blue: 0.36), dark = Color(red: 0.79, green: 0.42, blue: 0.27)
        let by = y - 8 * u - CGFloat(abs(wob)) * 3 * u
        for i in 0..<6 { // legs, alternating
            let lx = x + 24 * u + CGFloat(i) * 5 * u
            let sway = CGFloat((i % 2 == 0 ? wob : -wob)) * 3 * u
            var l = Path(); l.move(to: CGPoint(x: lx, y: by)); l.addLine(to: CGPoint(x: lx + sway, y: y))
            g.stroke(l, with: .color(dark), lineWidth: max(2 * u, 1))
        }
        scroll(&g, CGRect(x: x + 28 * u, y: by - 40 * u, width: 30 * u, height: 22 * u), u: u)
        g.fill(Path(ellipseIn: CGRect(x: x + 14 * u, y: by - 22 * u, width: 50 * u, height: 24 * u)), with: .color(orange))
        for sx in [x + 27 * u, x + 51 * u] {
            var st = Path(); st.move(to: CGPoint(x: sx, y: by - 20 * u)); st.addLine(to: CGPoint(x: sx, y: by - 28 * u))
            g.stroke(st, with: .color(orange), lineWidth: max(2 * u, 1))
            eye(&g, CGPoint(x: sx, y: by - 30 * u), r: 3 * u)
        }
        let claw = CGFloat(wob) * 2 * u
        g.fill(Path(ellipseIn: CGRect(x: x + 2 * u, y: by - 18 * u - claw, width: 13 * u, height: 11 * u)), with: .color(orange))
        g.fill(Path(ellipseIn: CGRect(x: x + 63 * u, y: by - 18 * u + claw, width: 13 * u, height: 11 * u)), with: .color(orange))
    }

    func octopus(_ g: inout GraphicsContext, x: CGFloat, y: CGFloat, u: CGFloat, wob: Double) {
        let purple = Color(red: 0.61, green: 0.42, blue: 0.84), deep = Color(red: 0.53, green: 0.35, blue: 0.77)
        let by = y - CGFloat(wob) * 6 * u
        for i in 0..<5 {
            let tx = x + 18 * u + CGFloat(i) * 8 * u
            let len = (26 + CGFloat(i % 2) * 6) * u + CGFloat(sin(wob * 3 + Double(i))) * 4 * u
            var t = Path(); t.move(to: CGPoint(x: tx, y: by)); t.addQuadCurve(to: CGPoint(x: tx + CGFloat(wob) * 4 * u, y: by + len), control: CGPoint(x: tx - CGFloat(wob) * 6 * u, y: by + len / 2))
            g.stroke(t, with: .color(deep), style: StrokeStyle(lineWidth: max(5 * u, 1), lineCap: .round))
        }
        var head = Path()
        head.move(to: CGPoint(x: x + 12 * u, y: by + 4 * u))
        head.addCurve(to: CGPoint(x: x + 62 * u, y: by + 4 * u), control1: CGPoint(x: x + 10 * u, y: by - 40 * u), control2: CGPoint(x: x + 64 * u, y: by - 40 * u))
        head.closeSubpath()
        g.fill(head, with: .color(purple))
        eye(&g, CGPoint(x: x + 29 * u, y: by - 8 * u), r: 4 * u)
        eye(&g, CGPoint(x: x + 45 * u, y: by - 8 * u), r: 4 * u)
        scroll(&g, CGRect(x: x + 24 * u, y: by - 46 * u, width: 28 * u, height: 16 * u), u: u)
    }

    func turtle(_ g: inout GraphicsContext, x: CGFloat, y: CGFloat, u: CGFloat, wob: Double) {
        let green = Color(red: 0.25, green: 0.48, blue: 0.3), light = Color(red: 0.5, green: 0.7, blue: 0.54)
        let by = y - 10 * u - CGFloat(abs(wob)) * 2 * u
        for i in 0..<3 {
            let lx = x + 18 * u + CGFloat(i) * 16 * u + CGFloat(i % 2 == 0 ? wob : -wob) * 3 * u
            g.fill(Path(roundedRect: CGRect(x: lx, y: by - 2 * u, width: 9 * u, height: 12 * u), cornerRadius: 3 * u), with: .color(light))
        }
        var sh = Path()
        sh.move(to: CGPoint(x: x + 12 * u, y: by + 2 * u))
        sh.addCurve(to: CGPoint(x: x + 66 * u, y: by + 2 * u), control1: CGPoint(x: x + 12 * u, y: by - 34 * u), control2: CGPoint(x: x + 66 * u, y: by - 34 * u))
        sh.closeSubpath()
        g.fill(sh, with: .color(green))
        var hx = Path()
        hx.move(to: CGPoint(x: x + 28 * u, y: by)); hx.addLine(to: CGPoint(x: x + 33 * u, y: by - 14 * u)); hx.addLine(to: CGPoint(x: x + 45 * u, y: by - 14 * u)); hx.addLine(to: CGPoint(x: x + 50 * u, y: by))
        g.stroke(hx, with: .color(light), lineWidth: max(1.5 * u, 1))
        g.fill(Path(ellipseIn: CGRect(x: x + 64 * u, y: by - 14 * u, width: 18 * u, height: 13 * u)), with: .color(light))
        g.fill(Path(ellipseIn: CGRect(x: x + 74 * u, y: by - 11 * u, width: 3.5 * u, height: 3.5 * u)), with: .color(Color(red: 0.09, green: 0.1, blue: 0.11)))
        scroll(&g, CGRect(x: x + 26 * u, y: by - 40 * u, width: 26 * u, height: 15 * u), u: u)
    }

    func puffer(_ g: inout GraphicsContext, x: CGFloat, y: CGFloat, u: CGFloat, t: Double, wob: Double) {
        let yellow = Color(red: 0.95, green: 0.81, blue: 0.36), spike = Color(red: 0.89, green: 0.72, blue: 0.29)
        // It puffs as each step lands: four times a cycle.
        let beat = (t * 4).truncatingRemainder(dividingBy: 1)
        let r = (20 + (beat > 0.6 && beat < 0.85 ? 4.5 : 0)) * u
        let c = CGPoint(x: x + 36 * u, y: y - CGFloat(wob) * 6 * u)
        for a in stride(from: 0.0, to: 2 * Double.pi, by: Double.pi / 5) {
            let ca = CGFloat(Foundation.cos(a)), sa = CGFloat(Foundation.sin(a))
            var s = Path()
            s.move(to: CGPoint(x: c.x + ca * r, y: c.y + sa * r))
            s.addLine(to: CGPoint(x: c.x + ca * (r + 6 * u), y: c.y + sa * (r + 6 * u)))
            g.stroke(s, with: .color(spike), lineWidth: max(2 * u, 1))
        }
        var tail = Path()
        tail.move(to: CGPoint(x: c.x - r + 2 * u, y: c.y)); tail.addLine(to: CGPoint(x: c.x - r - 10 * u, y: c.y - 7 * u)); tail.addLine(to: CGPoint(x: c.x - r - 10 * u, y: c.y + 7 * u)); tail.closeSubpath()
        g.fill(tail, with: .color(spike))
        g.fill(Path(ellipseIn: CGRect(x: c.x - r, y: c.y - r, width: 2 * r, height: 2 * r)), with: .color(yellow))
        eye(&g, CGPoint(x: c.x + 8 * u, y: c.y - 5 * u), r: 4 * u)
        scroll(&g, CGRect(x: c.x - 13 * u, y: c.y - r - 16 * u, width: 26 * u, height: 14 * u), u: u)
    }

    func snail(_ g: inout GraphicsContext, x: CGFloat, y: CGFloat, u: CGFloat, p: Double, wob: Double) {
        let body = Color(red: 0.79, green: 0.73, blue: 0.56)
        var b = Path()
        b.move(to: CGPoint(x: x + 4 * u, y: y))
        b.addLine(to: CGPoint(x: x + 84 * u, y: y))
        b.addQuadCurve(to: CGPoint(x: x + 78 * u, y: y - 10 * u), control: CGPoint(x: x + 90 * u, y: y - 8 * u))
        b.addLine(to: CGPoint(x: x + 4 * u, y: y - 6 * u))
        b.closeSubpath()
        g.fill(b, with: .color(body))
        for (dx, top) in [(76.0, 30.0), (84.0, 32.0)] {
            var st = Path(); st.move(to: CGPoint(x: x + CGFloat(dx) * u, y: y - 8 * u)); st.addLine(to: CGPoint(x: x + CGFloat(dx + 2) * u, y: y - CGFloat(top) * u + CGFloat(wob) * u))
            g.stroke(st, with: .color(body), lineWidth: max(3 * u, 1))
            eye(&g, CGPoint(x: x + CGFloat(dx + 2) * u, y: y - CGFloat(top + 2) * u + CGFloat(wob) * u), r: 2.5 * u)
        }
        // Its own house, repainted from the old agent's colour to the new one's on the way.
        let shellColor = p < 0.45 ? from : p > 0.6 ? to : (p < 0.53 ? from.opacity(0.6) : to.opacity(0.7))
        let c = CGPoint(x: x + 42 * u, y: y - 28 * u)
        g.fill(Path(ellipseIn: CGRect(x: c.x - 22 * u, y: c.y - 22 * u, width: 44 * u, height: 44 * u)), with: .color(shellColor.opacity(0.3)))
        g.stroke(Path(ellipseIn: CGRect(x: c.x - 22 * u, y: c.y - 22 * u, width: 44 * u, height: 44 * u)), with: .color(shellColor), lineWidth: max(3 * u, 1))
        var sp = Path()
        sp.addArc(center: c, radius: 12 * u, startAngle: .degrees(0), endAngle: .degrees(300), clockwise: false)
        sp.addArc(center: CGPoint(x: c.x + 3 * u, y: c.y + 2 * u), radius: 6 * u, startAngle: .degrees(300), endAngle: .degrees(630), clockwise: false)
        g.stroke(sp, with: .color(shellColor), lineWidth: max(2.5 * u, 1))
        scroll(&g, CGRect(x: c.x - 11 * u, y: c.y - 34 * u, width: 22 * u, height: 11 * u), u: u)
    }

    func bot(_ g: inout GraphicsContext, x: CGFloat, y: CGFloat, u: CGFloat, t: Double, wob: Double) {
        let metal = Color(red: 0.72, green: 0.76, blue: 0.81), dark = Color(red: 0.56, green: 0.6, blue: 0.66)
        let by = y - 16 * u - CGFloat(abs(wob)) * 2 * u
        let spin = t * 18 * .pi
        for wx in [x + 14 * u, x + 50 * u] {
            let c = CGPoint(x: wx, y: y - 8 * u)
            g.fill(Path(ellipseIn: CGRect(x: c.x - 8 * u, y: c.y - 8 * u, width: 16 * u, height: 16 * u)), with: .color(Color(red: 0.23, green: 0.25, blue: 0.28)))
            let cs = CGFloat(Foundation.cos(spin)), sn = CGFloat(Foundation.sin(spin))
            var sp = Path(); sp.move(to: CGPoint(x: c.x + cs * 7 * u, y: c.y + sn * 7 * u)); sp.addLine(to: CGPoint(x: c.x - cs * 7 * u, y: c.y - sn * 7 * u))
            g.stroke(sp, with: .color(Color(red: 0.6, green: 0.63, blue: 0.66)), lineWidth: max(2 * u, 1))
        }
        g.fill(Path(roundedRect: CGRect(x: x + 6 * u, y: by - 22 * u, width: 52 * u, height: 22 * u), cornerRadius: 5 * u), with: .color(dark))
        scroll(&g, CGRect(x: x + 18 * u, y: by - 19 * u, width: 28 * u, height: 15 * u), u: u)
        g.fill(Path(roundedRect: CGRect(x: x + 12 * u, y: by - 48 * u, width: 40 * u, height: 24 * u), cornerRadius: 6 * u), with: .color(metal))
        for ex in [x + 22 * u, x + 38 * u] {
            g.fill(Path(ellipseIn: CGRect(x: ex, y: by - 40 * u, width: 7 * u, height: 7 * u)), with: .color(Color(red: 0.17, green: 0.49, blue: 0.83)))
        }
        var ant = Path(); ant.move(to: CGPoint(x: x + 32 * u, y: by - 48 * u)); ant.addLine(to: CGPoint(x: x + 32 * u, y: by - 56 * u))
        g.stroke(ant, with: .color(Color(red: 0.6, green: 0.63, blue: 0.66)), lineWidth: max(u, 1))
        let on = (t * 10).truncatingRemainder(dividingBy: 1) < 0.5
        g.fill(Path(ellipseIn: CGRect(x: x + 29.5 * u, y: by - 61 * u, width: 5 * u, height: 5 * u)), with: .color(Color(red: 0.95, green: 0.43, blue: 0.43).opacity(on ? 1 : 0.25)))
    }
}

/// The card a chat shows while it changes agents.
struct ChatMovingCard: View {
    @Environment(\.conchTheme) private var look
    let move: ChatMove
    let done: Int
    let turns: Int
    let fromTitle: String
    let toTitle: String
    let fromColor: Color
    let toColor: Color
    let cancel: (() -> Void)?
    @AppStorage(ChatMoveLook.styleKey) private var style = "smooth"
    @AppStorage(ChatMoveLook.characterKey) private var chosen = "crab"

    var body: some View {
        let _ = look
        let character = chatCharacter(chosen, seed: Int(move.began.timeIntervalSince1970))
        let still = NSWorkspace.shared.accessibilityDisplayShouldReduceMotion
        let labels = chatMoveLabels(from: fromTitle, to: toTitle, handoff: move.handoff)
        VStack(alignment: .leading, spacing: 16) {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Text("Moving this conversation to \(toTitle)").font(.ui(size: 15, weight: .semibold)).foregroundStyle(Theme.text)
                Text("\(turns) turn\(turns == 1 ? "" : "s") · a few seconds").font(.ui(size: 12.5)).foregroundStyle(Theme.muted)
            }
            if !still {
                MoveScene(character: character, from: fromColor, to: toColor, pixel: style == "pixel").frame(height: 150)
            }
            LazyVGrid(columns: [GridItem(.flexible(), alignment: .leading), GridItem(.flexible(), alignment: .leading)], spacing: 8) {
                ForEach(Array(labels.enumerated()), id: \.offset) { i, l in
                    HStack(spacing: 9) {
                        if i < done {
                            Text("✓").foregroundStyle(Theme.ok).frame(width: 14)
                        } else if i == done {
                            ProgressView().controlSize(.mini).frame(width: 14)
                        } else {
                            Text("·").foregroundStyle(Theme.muted).frame(width: 14)
                        }
                        Text(l).font(.ui(size: 13)).foregroundStyle(i <= done ? Theme.text : Theme.muted)
                    }
                }
            }
            HStack {
                Text("Nothing is lost: \(fromTitle)'s conversation is only read, and Switch Back is one click.")
                    .font(.ui(size: 12)).foregroundStyle(Theme.muted)
                Spacer()
                if let cancel { Button("Cancel", action: cancel).buttonStyle(.link).font(.ui(size: 12)) }
            }
        }
        .padding(.horizontal, 24).padding(.vertical, 20)
        .background(RoundedRectangle(cornerRadius: 14).fill(Theme.window))
        .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.spot.opacity(0.4)))
        .shadow(color: .black.opacity(0.2), radius: 16, y: 6)
    }
}

/// Settings → Mac App: who carries a chat's conversation while it changes
/// agents, and how it is drawn. Kept in the app's preferences: a look,
/// not something a server or another machine needs.
struct SwitchAnimationCard: View {
    @Environment(\.conchTheme) private var look
    @AppStorage(ChatMoveLook.styleKey) private var style = "smooth"
    @AppStorage(ChatMoveLook.characterKey) private var chosen = "crab"

    var body: some View {
        let _ = look
        SettingsCard(title: "Switching Agents") {
            VStack(alignment: .leading, spacing: 12) {
                Text("Shown in a chat while its conversation moves to another agent. Reduce Motion shows the steps alone.")
                    .font(.ui(size: 12)).foregroundStyle(Theme.muted)
                Picker("Style", selection: $style) {
                    Text("Smooth").tag("smooth")
                    Text("Pixel").tag("pixel")
                }
                .pickerStyle(.segmented).frame(width: 220)
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 170), spacing: 10)], spacing: 10) {
                    ForEach(ChatCharacter.allCases, id: \.self) { c in
                        Button { chosen = c.rawValue } label: {
                            VStack(alignment: .leading, spacing: 4) {
                                MoveScene(character: c, from: Theme.color(agentColor("claude") ?? Theme.current.muted),
                                          to: Theme.color(agentColor("codex") ?? Theme.current.muted), pixel: style == "pixel",
                                          still: chosen != c.rawValue)
                                    .frame(height: 84)
                                Text(c.title).font(.ui(size: 12, weight: .medium)).foregroundStyle(Theme.text)
                                Text(c.blurb).font(.ui(size: 11)).foregroundStyle(Theme.muted).lineLimit(1)
                            }
                            .padding(6)
                            .background(RoundedRectangle(cornerRadius: 9).stroke(chosen == c.rawValue ? Theme.spot : Theme.line, lineWidth: chosen == c.rawValue ? 2 : 1))
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }
                }
                Toggle("Surprise Me: a different one each time", isOn: Binding(get: { chosen == "surprise" }, set: { chosen = $0 ? "surprise" : "crab" }))
                    .toggleStyle(.checkbox).font(.ui(size: 12))
            }
            .padding(14)
        }
    }
}
