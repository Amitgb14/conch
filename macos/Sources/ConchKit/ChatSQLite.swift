import Foundation
import SQLite3

/// A SQLite database a reply names, read only: its tables and the first
/// rows of one, for the chat to show. Opened read-only and immutable, so
/// nothing an agent is writing is locked or changed by looking.
public final class ChatSQLite {
    public struct Rows: Equatable, Sendable {
        public var columns: [String]
        public var rows: [[String]]
        public var total: Int

        public init(columns: [String], rows: [[String]], total: Int) {
            self.columns = columns
            self.rows = rows
            self.total = total
        }
    }

    private var db: OpaquePointer?

    public init(path: String) throws {
        guard FileManager.default.fileExists(atPath: path) else { throw CocoaError(.fileNoSuchFile) }
        let uri = "file:" + (path.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? path) + "?mode=ro&immutable=1"
        guard sqlite3_open_v2(uri, &db, SQLITE_OPEN_READONLY | SQLITE_OPEN_URI, nil) == SQLITE_OK else {
            sqlite3_close(db)
            throw CocoaError(.fileReadCorruptFile)
        }
    }

    deinit { sqlite3_close(db) }

    /// Its tables and views, by name.
    public func tables() -> [String] {
        query("SELECT name FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name").rows.map { $0[0] }
    }

    /// A table's first rows, and how many it has. A name that is not one
    /// of its tables reads nothing: names are matched, never pasted in.
    public func rows(table: String, limit: Int) -> Rows {
        guard tables().contains(table) else { return Rows(columns: [], rows: [], total: 0) }
        let q = "\"" + table.replacingOccurrences(of: "\"", with: "\"\"") + "\""
        var r = query("SELECT * FROM \(q) LIMIT \(max(limit, 0))")
        r.total = Int(query("SELECT count(*) FROM \(q)").rows.first?.first ?? "0") ?? 0
        return r
    }

    private func query(_ sql: String) -> Rows {
        var stmt: OpaquePointer?
        guard sqlite3_prepare_v2(db, sql, -1, &stmt, nil) == SQLITE_OK else { return Rows(columns: [], rows: [], total: 0) }
        defer { sqlite3_finalize(stmt) }
        let n = sqlite3_column_count(stmt)
        let cols = (0..<n).map { String(cString: sqlite3_column_name(stmt, $0)) }
        var rows: [[String]] = []
        while sqlite3_step(stmt) == SQLITE_ROW {
            rows.append((0..<n).map { c in
                switch sqlite3_column_type(stmt, c) {
                case SQLITE_NULL: return "NULL"
                case SQLITE_BLOB: return "<\(sqlite3_column_bytes(stmt, c)) bytes>"
                default: return sqlite3_column_text(stmt, c).map { String(cString: $0) } ?? ""
                }
            })
        }
        return Rows(columns: cols, rows: rows, total: rows.count)
    }

    /// For tests: a database made from SQL.
    static func execForTest(path: String, sql: String) throws {
        var db: OpaquePointer?
        guard sqlite3_open(path, &db) == SQLITE_OK else { throw CocoaError(.fileWriteUnknown) }
        defer { sqlite3_close(db) }
        guard sqlite3_exec(db, sql, nil, nil, nil) == SQLITE_OK else { throw CocoaError(.fileWriteUnknown) }
    }
}
