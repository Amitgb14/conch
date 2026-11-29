import Foundation

// Conch.app's own update (#204): what `conch app update check -json` says,
// when to ask it, and what a newer release found does — offered in the
// status bar, installed unasked when [app] auto_update says so, or nothing
// once the person has skipped that version. The asking, downloading and
// verifying are the bundled conch's (internal/update/app.go), so they are
// tested in Go against a fake release server.

/// What the check found. Optional where the Go side omits an empty field.
public struct AppUpdateCheck: Codable, Equatable, Sendable {
    public var current: String
    public var dev: Bool
    public var latest: String?
    public var newer: Bool
    public var notes: String?
    public var asset: String?
    public var unavailable: String?

    public init(current: String, dev: Bool = false, latest: String? = nil, newer: Bool = false,
                notes: String? = nil, asset: String? = nil, unavailable: String? = nil) {
        self.current = current
        self.dev = dev
        self.latest = latest
        self.newer = newer
        self.notes = notes
        self.asset = asset
        self.unavailable = unavailable
    }

    public init(from d: Decoder) throws {
        let c = try d.container(keyedBy: CodingKeys.self)
        current = try c.decode(String.self, forKey: .current)
        dev = try c.decodeIfPresent(Bool.self, forKey: .dev) ?? false
        latest = try c.decodeIfPresent(String.self, forKey: .latest)
        newer = try c.decodeIfPresent(Bool.self, forKey: .newer) ?? false
        notes = try c.decodeIfPresent(String.self, forKey: .notes)
        asset = try c.decodeIfPresent(String.self, forKey: .asset)
        unavailable = try c.decodeIfPresent(String.self, forKey: .unavailable)
    }

    /// What the status bar says of it.
    public var banner: String { "Conch \(latest ?? "") is available" }

    /// Whether there is an archive for this Mac to install.
    public var canInstall: Bool { newer && !(asset ?? "").isEmpty }
}

/// A build from source, which updates from source and never asks.
public func isDevBuild(_ version: String) -> Bool {
    version.isEmpty || version.contains("dev")
}

/// [app] check_updates (on unless false), auto_update (off unless true)
/// and update_check_hours (every hour unless said, 1 to 168).
public struct AppUpdatePrefs: Equatable, Sendable {
    public static let hoursRange = 1...168
    public var check: Bool
    public var auto: Bool
    public var hours: Int
    public init(check: Bool = true, auto: Bool = false, hours: Int = 1) {
        self.check = check
        self.auto = auto
        self.hours = min(max(hours, Self.hoursRange.lowerBound), Self.hoursRange.upperBound)
    }
    public init(toml: String?) {
        // Read as a whole number; anything else (a word, 1.5) is the default.
        let h = tomlSetting("app", "update_check_hours", in: toml).flatMap { Int($0) } ?? 1
        self.init(check: tomlSetting("app", "check_updates", in: toml) != "false",
                  auto: tomlSetting("app", "auto_update", in: toml) == "true",
                  hours: h)
    }
    /// How long between checks.
    public var interval: TimeInterval { TimeInterval(hours) * 3600 }
}

/// When the check is due. last is when it last asked, kept by the app
/// between launches. It was once a day, so a release reached somebody up
/// to a day after it was out (0.2.3); it is now at every launch and then
/// every [app] update_check_hours — one small request each.
public struct UpdateSchedule: Equatable, Sendable {
    public var last: Date?
    public init(last: Date?) { self.last = last }

    /// Whether a launch asks: always, unless turned off or a build from
    /// source — whenever the last check was.
    public static func atLaunch(prefs: AppUpdatePrefs, version: String) -> Bool {
        prefs.check && !isDevBuild(version)
    }

    /// Due an interval after the last check, or at once when there was
    /// none — or when the clock now reads earlier than it, since time
    /// counted from a moment that has not come would never pass. Never
    /// when it is turned off or this is a build from source.
    public func due(now: Date, prefs: AppUpdatePrefs, version: String) -> Bool {
        guard Self.atLaunch(prefs: prefs, version: version) else { return false }
        guard let last else { return true }
        return now < last || now.timeIntervalSince(last) >= prefs.interval
    }

    /// When the next check falls.
    public func next(now: Date, prefs: AppUpdatePrefs) -> Date {
        guard let last, last <= now else { return now }
        return max(now, last.addingTimeInterval(prefs.interval))
    }
}

/// Whether a check that found latest says so in a notification: once a
/// version (told is the one the person was last told of), so an hourly
/// check finding it again is not news. An install that fails forgets it
/// (`toldAfterFailedInstall`), so the next check tells again rather than
/// leaving somebody told of a release they could not install — 0.2.3's
/// app archive went up after its tag, and a check in between was told
/// once and never again.
public func notifies(latest: String?, told: String?) -> Bool {
    guard let latest, !latest.isEmpty else { return false }
    return latest != told
}

/// What is kept as told after installing v failed: nothing if v was it.
public func toldAfterFailedInstall(_ v: String, told: String?) -> String? {
    told == v ? nil : told
}

/// What a check's answer leads to.
public enum AppUpdateStep: Equatable, Sendable {
    /// Nothing to say.
    case none
    /// Said in the status bar, with Install, Later and Skip This Version.
    case offer(AppUpdateCheck)
    /// [app] auto_update: installed without asking.
    case install(String)
    /// Asked for by hand: nothing newer than this.
    case upToDate(String)
    /// Asked for by hand on a build from source.
    case fromSource(String)
}

/// The step for a check's answer. manual is Check for Updates… from the
/// menu, which says what it found even when that is nothing, offers a
/// skipped version again, and never installs unseen.
public func appUpdateStep(_ c: AppUpdateCheck, prefs: AppUpdatePrefs, skipped: String?, manual: Bool) -> AppUpdateStep {
    if c.dev { return manual ? .fromSource(c.current) : .none }
    guard c.newer, let latest = c.latest else { return manual ? .upToDate(c.current) : .none }
    if !manual && skipped == latest { return .none }
    if !manual && prefs.auto && c.canInstall { return .install(latest) }
    return .offer(c)
}

/// Whether this launch is the first of a version an update installed:
/// the app notes the version it installed before it relaunches, and the
/// launch running it offers to reload the server onto its conch.
public func updatedSince(installed: String?, running: String) -> Bool {
    guard let installed, !installed.isEmpty else { return false }
    return installed == running
}

/// Whether a quit relaunches the app. A relaunch is asked for, then the
/// app quits — and that quit can be cancelled (unsaved edits). The helper
/// that reopens the app starts only once it is really terminating: started
/// before, it outlived a cancelled quit and reopened Conch at the next one.
public struct RelaunchOnQuit: Equatable, Sendable {
    public private(set) var wanted = false
    public init() {}
    public mutating func ask() { wanted = true }
    public mutating func cancelled() { wanted = false }
    /// Terminating: whether to start the helper now, once.
    public mutating func terminating() -> Bool {
        defer { wanted = false }
        return wanted
    }
}

/// What relaunches the app once this process has quit: a shell waiting for
/// the pid to be gone, then open. The app's path is the script's $0.
public func relaunchCommand(pid: Int32, app: String) -> [String] {
    ["/bin/sh", "-c", "while kill -0 \(pid) 2>/dev/null; do sleep 0.2; done; exec /usr/bin/open \"$0\"", app]
}

/// Where the app an update replaced is kept, hidden beside it and without
/// .app so LaunchServices offers no second Conch: internal/update's
/// previousApp, which puts it there.
public func previousAppPath(_ app: String) -> String {
    let dir = (app as NSString).deletingLastPathComponent
    return (dir as NSString).appendingPathComponent("." + (app as NSString).lastPathComponent + ".previous")
}
