import AppKit
import Combine
import Darwin
import Foundation
import ServiceManagement
import UserNotifications

enum AppAppearanceMode: String, CaseIterable, Identifiable {
    case system
    case light
    case dark

    var id: String { rawValue }

    var label: String {
        switch self {
        case .system: return "跟随系统"
        case .light: return "浅色"
        case .dark: return "深色"
        }
    }

    var nsAppearance: NSAppearance? {
        switch self {
        case .system: return nil
        case .light: return NSAppearance(named: .aqua)
        case .dark: return NSAppearance(named: .darkAqua)
        }
    }
}

struct PreauthProgress: Codable, Equatable {
    let running: Bool
    let phase: String
    let scope: String
    let loaded: Int
    let total: Int
    let lastError: String

    enum CodingKeys: String, CodingKey {
        case running
        case phase
        case scope
        case loaded
        case total
        case lastError = "last_error"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.running = try c.decodeIfPresent(Bool.self, forKey: .running) ?? false
        self.phase = try c.decodeIfPresent(String.self, forKey: .phase) ?? ""
        self.scope = try c.decodeIfPresent(String.self, forKey: .scope) ?? ""
        self.loaded = try c.decodeIfPresent(Int.self, forKey: .loaded) ?? 0
        self.total = try c.decodeIfPresent(Int.self, forKey: .total) ?? 0
        self.lastError = try c.decodeIfPresent(String.self, forKey: .lastError) ?? ""
    }
}

struct SnapshotItemView: Codable, Identifiable, Equatable {
    let id: String
    let title: String
    let vaultName: String
    let category: String
    let tags: [String]

    enum CodingKeys: String, CodingKey {
        case id
        case title
        case vaultName = "vault_name"
        case category
        case tags
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? UUID().uuidString
        self.title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        self.vaultName = try c.decodeIfPresent(String.self, forKey: .vaultName) ?? ""
        self.category = try c.decodeIfPresent(String.self, forKey: .category) ?? ""
        self.tags = try c.decodeIfPresent([String].self, forKey: .tags) ?? []
    }
}

struct SnapshotEndInfo: Codable, Equatable {
    let kind: String
    let reason: String
    let endedAt: String
    let itemCount: Int

    enum CodingKeys: String, CodingKey {
        case kind
        case reason
        case endedAt = "ended_at"
        case itemCount = "item_count"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? ""
        self.reason = try c.decodeIfPresent(String.self, forKey: .reason) ?? ""
        self.endedAt = try c.decodeIfPresent(String.self, forKey: .endedAt) ?? ""
        self.itemCount = try c.decodeIfPresent(Int.self, forKey: .itemCount) ?? 0
    }
}

struct SnapshotSummary: Codable, Equatable {
    let active: Bool
    let scope: String
    let scopeLabel: String
    let categories: [String]
    let vaultFilter: String
    let tagsFilter: [String]
    let itemCount: Int
    let vaultCount: Int
    let totalBytes: Int64
    let createdAt: String
    let expiresAt: String
    let ttlSeconds: Int64
    let remainingSeconds: Int64
    let keepOnLock: Bool
    let incomplete: Bool
    let failedCount: Int
    let newItemsDetected: Int
    let items: [SnapshotItemView]

    enum CodingKeys: String, CodingKey {
        case active
        case scope
        case scopeLabel = "scope_label"
        case categories
        case vaultFilter = "vault_filter"
        case tagsFilter = "tags_filter"
        case itemCount = "item_count"
        case vaultCount = "vault_count"
        case totalBytes = "total_bytes"
        case createdAt = "created_at"
        case expiresAt = "expires_at"
        case ttlSeconds = "ttl_seconds"
        case remainingSeconds = "remaining_seconds"
        case keepOnLock = "keep_on_lock"
        case incomplete
        case failedCount = "failed_count"
        case newItemsDetected = "new_items_detected"
        case items
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.active = try c.decodeIfPresent(Bool.self, forKey: .active) ?? false
        self.scope = try c.decodeIfPresent(String.self, forKey: .scope) ?? ""
        self.scopeLabel = try c.decodeIfPresent(String.self, forKey: .scopeLabel) ?? ""
        self.categories = try c.decodeIfPresent([String].self, forKey: .categories) ?? []
        self.vaultFilter = try c.decodeIfPresent(String.self, forKey: .vaultFilter) ?? ""
        self.tagsFilter = try c.decodeIfPresent([String].self, forKey: .tagsFilter) ?? []
        self.itemCount = try c.decodeIfPresent(Int.self, forKey: .itemCount) ?? 0
        self.vaultCount = try c.decodeIfPresent(Int.self, forKey: .vaultCount) ?? 0
        self.totalBytes = try c.decodeIfPresent(Int64.self, forKey: .totalBytes) ?? 0
        self.createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
        self.expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt) ?? ""
        self.ttlSeconds = try c.decodeIfPresent(Int64.self, forKey: .ttlSeconds) ?? 0
        self.remainingSeconds = try c.decodeIfPresent(Int64.self, forKey: .remainingSeconds) ?? 0
        self.keepOnLock = try c.decodeIfPresent(Bool.self, forKey: .keepOnLock) ?? false
        self.incomplete = try c.decodeIfPresent(Bool.self, forKey: .incomplete) ?? false
        self.failedCount = try c.decodeIfPresent(Int.self, forKey: .failedCount) ?? 0
        self.newItemsDetected = try c.decodeIfPresent(Int.self, forKey: .newItemsDetected) ?? 0
        self.items = try c.decodeIfPresent([SnapshotItemView].self, forKey: .items) ?? []
    }
}

struct SSHClientInfo: Codable, Equatable {
    let path: String
    let resolvedPath: String
    let kind: String
    let version: String
    let gitSSHCommand: String

    enum CodingKeys: String, CodingKey {
        case path
        case resolvedPath = "resolved_path"
        case kind
        case version
        case gitSSHCommand = "git_ssh_command"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        self.resolvedPath = try c.decodeIfPresent(String.self, forKey: .resolvedPath) ?? ""
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? ""
        self.version = try c.decodeIfPresent(String.self, forKey: .version) ?? ""
        self.gitSSHCommand = try c.decodeIfPresent(String.self, forKey: .gitSSHCommand) ?? ""
    }
}

struct CacheConfig: Codable, Equatable {
    var enabled: Bool
    var ttlSeconds: Int64
    var listTTLSeconds: Int64
    var inflightTimeoutSeconds: Int64
    var maxEntries: Int
    var maxEntryBytes: Int
    var maxTotalBytes: Int64
    var clearOnScreenLock: Bool
    var preauthScope: String
    var preauthTTLSeconds: Int64
    var preauthKeepOnLock: Bool
    var sshAgentEnabled: Bool
    var sshAgentMode: String
    var analyticsEnabled: Bool
    var analyticsRetentionDays: Int
    var analyticsRecordTargetHint: Bool
    var snapshotMissPolicy: String
    var knownOpVersion: String

    enum CodingKeys: String, CodingKey {
        case enabled
        case ttlSeconds = "ttl_seconds"
        case listTTLSeconds = "list_ttl_seconds"
        case inflightTimeoutSeconds = "inflight_timeout_seconds"
        case maxEntries = "max_entries"
        case maxEntryBytes = "max_entry_bytes"
        case maxTotalBytes = "max_total_bytes"
        case clearOnScreenLock = "clear_on_screen_lock"
        case preauthScope = "preauth_scope"
        case preauthTTLSeconds = "preauth_ttl_seconds"
        case preauthKeepOnLock = "preauth_keep_on_lock"
        case sshAgentEnabled = "ssh_agent_enabled"
        case sshAgentMode = "ssh_agent_mode"
        case analyticsEnabled = "analytics_enabled"
        case analyticsRetentionDays = "analytics_retention_days"
        case analyticsRecordTargetHint = "analytics_record_target_hint"
        case snapshotMissPolicy = "snapshot_miss_policy"
        case knownOpVersion = "known_op_version"
    }

    static let defaultValue = CacheConfig(
        enabled: true,
        ttlSeconds: 259200,
        listTTLSeconds: 60,
        inflightTimeoutSeconds: 180,
        maxEntries: 512,
        maxEntryBytes: 2 * 1024 * 1024,
        maxTotalBytes: 64 * 1024 * 1024,
        clearOnScreenLock: false,
        preauthScope: "work",
        preauthTTLSeconds: 259200,
        preauthKeepOnLock: true,
        sshAgentEnabled: false,
        sshAgentMode: "match",
        analyticsEnabled: true,
        analyticsRetentionDays: 90,
        analyticsRecordTargetHint: true,
        snapshotMissPolicy: "agents",
        knownOpVersion: ""
    )

    init(
        enabled: Bool,
        ttlSeconds: Int64,
        listTTLSeconds: Int64,
        inflightTimeoutSeconds: Int64,
        maxEntries: Int,
        maxEntryBytes: Int,
        maxTotalBytes: Int64,
        clearOnScreenLock: Bool,
        preauthScope: String,
        preauthTTLSeconds: Int64,
        preauthKeepOnLock: Bool,
        sshAgentEnabled: Bool = false,
        sshAgentMode: String = "match",
        analyticsEnabled: Bool = true,
        analyticsRetentionDays: Int = 90,
        analyticsRecordTargetHint: Bool = true,
        snapshotMissPolicy: String = "agents",
        knownOpVersion: String
    ) {
        self.enabled = enabled
        self.ttlSeconds = ttlSeconds
        self.listTTLSeconds = listTTLSeconds
        self.inflightTimeoutSeconds = inflightTimeoutSeconds
        self.maxEntries = maxEntries
        self.maxEntryBytes = maxEntryBytes
        self.maxTotalBytes = maxTotalBytes
        self.clearOnScreenLock = clearOnScreenLock
        self.preauthScope = preauthScope
        self.preauthTTLSeconds = preauthTTLSeconds
        self.preauthKeepOnLock = preauthKeepOnLock
        self.sshAgentEnabled = sshAgentEnabled
        self.sshAgentMode = sshAgentMode
        self.analyticsEnabled = analyticsEnabled
        self.analyticsRetentionDays = analyticsRetentionDays
        self.analyticsRecordTargetHint = analyticsRecordTargetHint
        self.snapshotMissPolicy = snapshotMissPolicy
        self.knownOpVersion = knownOpVersion
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let d = CacheConfig.defaultValue
        self.enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? d.enabled
        self.ttlSeconds = try c.decodeIfPresent(Int64.self, forKey: .ttlSeconds) ?? d.ttlSeconds
        self.listTTLSeconds = try c.decodeIfPresent(Int64.self, forKey: .listTTLSeconds) ?? d.listTTLSeconds
        self.inflightTimeoutSeconds = try c.decodeIfPresent(Int64.self, forKey: .inflightTimeoutSeconds) ?? d.inflightTimeoutSeconds
        self.maxEntries = try c.decodeIfPresent(Int.self, forKey: .maxEntries) ?? d.maxEntries
        self.maxEntryBytes = try c.decodeIfPresent(Int.self, forKey: .maxEntryBytes) ?? d.maxEntryBytes
        self.maxTotalBytes = try c.decodeIfPresent(Int64.self, forKey: .maxTotalBytes) ?? d.maxTotalBytes
        self.clearOnScreenLock = try c.decodeIfPresent(Bool.self, forKey: .clearOnScreenLock) ?? d.clearOnScreenLock
        self.preauthScope = try c.decodeIfPresent(String.self, forKey: .preauthScope) ?? d.preauthScope
        self.preauthTTLSeconds = try c.decodeIfPresent(Int64.self, forKey: .preauthTTLSeconds) ?? d.preauthTTLSeconds
        self.preauthKeepOnLock = try c.decodeIfPresent(Bool.self, forKey: .preauthKeepOnLock) ?? d.preauthKeepOnLock
        self.sshAgentEnabled = try c.decodeIfPresent(Bool.self, forKey: .sshAgentEnabled) ?? d.sshAgentEnabled
        let rawMode = (try c.decodeIfPresent(String.self, forKey: .sshAgentMode) ?? d.sshAgentMode).trimmingCharacters(in: .whitespacesAndNewlines)
        self.sshAgentMode = rawMode == "direct" ? "direct" : "match"
        self.analyticsEnabled = try c.decodeIfPresent(Bool.self, forKey: .analyticsEnabled) ?? d.analyticsEnabled
        self.analyticsRetentionDays = try c.decodeIfPresent(Int.self, forKey: .analyticsRetentionDays) ?? d.analyticsRetentionDays
        self.analyticsRecordTargetHint = try c.decodeIfPresent(Bool.self, forKey: .analyticsRecordTargetHint) ?? d.analyticsRecordTargetHint
        let rawMissPolicy = (try c.decodeIfPresent(String.self, forKey: .snapshotMissPolicy) ?? d.snapshotMissPolicy)
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        switch rawMissPolicy {
        case "strict", "passthrough", "agents":
            self.snapshotMissPolicy = rawMissPolicy
        default:
            self.snapshotMissPolicy = d.snapshotMissPolicy
        }
        self.knownOpVersion = try c.decodeIfPresent(String.self, forKey: .knownOpVersion) ?? d.knownOpVersion
    }
}

struct CachedItemSummary: Codable, Identifiable, Equatable {
    let id: String
    let summary: String
    let targetHint: String
    let createdAt: String
    let expiresAt: String
    let ttlSeconds: Int64
    let remainingSeconds: Int64
    let sizeBytes: Int

    enum CodingKeys: String, CodingKey {
        case id
        case summary
        case targetHint = "target_hint"
        case createdAt = "created_at"
        case expiresAt = "expires_at"
        case ttlSeconds = "ttl_seconds"
        case remainingSeconds = "remaining_seconds"
        case sizeBytes = "size_bytes"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        let summary = try c.decodeIfPresent(String.self, forKey: .summary) ?? "op"
        let createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
        let sizeBytes = try c.decodeIfPresent(Int.self, forKey: .sizeBytes) ?? 0
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? "\(summary)-\(createdAt)-\(sizeBytes)-\(UUID().uuidString.prefix(6))"
        self.summary = summary
        self.targetHint = try c.decodeIfPresent(String.self, forKey: .targetHint) ?? ""
        self.createdAt = createdAt
        self.expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt) ?? ""
        self.ttlSeconds = try c.decodeIfPresent(Int64.self, forKey: .ttlSeconds) ?? 259200
        self.remainingSeconds = try c.decodeIfPresent(Int64.self, forKey: .remainingSeconds) ?? 0
        self.sizeBytes = sizeBytes
    }
}

struct ActivityEvent: Codable, Identifiable, Equatable {
    let id: String
    let timestamp: String
    let caller: String
    let command: String
    let targetHint: String
    let outcome: String
    let sizeBytes: Int
    let missReason: String

    enum CodingKeys: String, CodingKey {
        case id
        case timestamp
        case caller
        case command
        case targetHint = "target_hint"
        case outcome
        case sizeBytes = "size_bytes"
        case missReason = "miss_reason"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? UUID().uuidString
        self.timestamp = try c.decodeIfPresent(String.self, forKey: .timestamp) ?? ""
        self.caller = try c.decodeIfPresent(String.self, forKey: .caller) ?? "op"
        self.command = try c.decodeIfPresent(String.self, forKey: .command) ?? "op"
        self.targetHint = try c.decodeIfPresent(String.self, forKey: .targetHint) ?? ""
        self.outcome = try c.decodeIfPresent(String.self, forKey: .outcome) ?? "hit"
        self.sizeBytes = try c.decodeIfPresent(Int.self, forKey: .sizeBytes) ?? 0
        self.missReason = try c.decodeIfPresent(String.self, forKey: .missReason) ?? ""
    }
}

struct HourlyBucket: Codable, Identifiable, Equatable {
    let hour: String
    let hits: UInt64
    let misses: UInt64

    var id: String { hour }
}

struct AnalyticsDailyStat: Codable, Identifiable, Equatable {
    let day: String
    let hits: UInt64
    let misses: UInt64
    let opSnapshotHits: UInt64
    let opOndemandHits: UInt64
    let sshHits: UInt64
    let sshMisses: UInt64
    let preauthCount: UInt64
    let bytesServed: Int64

    var id: String { day }

    enum CodingKeys: String, CodingKey {
        case day
        case hits
        case misses
        case opSnapshotHits = "op_snapshot_hits"
        case opOndemandHits = "op_ondemand_hits"
        case sshHits = "ssh_hits"
        case sshMisses = "ssh_misses"
        case preauthCount = "preauth_count"
        case bytesServed = "bytes_served"
    }

    init(
        day: String,
        hits: UInt64 = 0,
        misses: UInt64 = 0,
        opSnapshotHits: UInt64 = 0,
        opOndemandHits: UInt64 = 0,
        sshHits: UInt64 = 0,
        sshMisses: UInt64 = 0,
        preauthCount: UInt64 = 0,
        bytesServed: Int64 = 0
    ) {
        self.day = day
        self.hits = hits
        self.misses = misses
        self.opSnapshotHits = opSnapshotHits
        self.opOndemandHits = opOndemandHits
        self.sshHits = sshHits
        self.sshMisses = sshMisses
        self.preauthCount = preauthCount
        self.bytesServed = bytesServed
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.day = try c.decodeIfPresent(String.self, forKey: .day) ?? ""
        self.hits = try c.decodeIfPresent(UInt64.self, forKey: .hits) ?? 0
        self.misses = try c.decodeIfPresent(UInt64.self, forKey: .misses) ?? 0
        self.opSnapshotHits = try c.decodeIfPresent(UInt64.self, forKey: .opSnapshotHits) ?? 0
        self.opOndemandHits = try c.decodeIfPresent(UInt64.self, forKey: .opOndemandHits) ?? 0
        self.sshHits = try c.decodeIfPresent(UInt64.self, forKey: .sshHits) ?? 0
        self.sshMisses = try c.decodeIfPresent(UInt64.self, forKey: .sshMisses) ?? 0
        self.preauthCount = try c.decodeIfPresent(UInt64.self, forKey: .preauthCount) ?? 0
        self.bytesServed = try c.decodeIfPresent(Int64.self, forKey: .bytesServed) ?? 0
    }
}

struct AnalyticsBreakdownItem: Codable, Identifiable, Equatable {
    let name: String
    let hits: UInt64
    let misses: UInt64
    let total: UInt64

    var id: String { name }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.hits = try c.decodeIfPresent(UInt64.self, forKey: .hits) ?? 0
        self.misses = try c.decodeIfPresent(UInt64.self, forKey: .misses) ?? 0
        self.total = try c.decodeIfPresent(UInt64.self, forKey: .total) ?? (hits + misses)
    }
}

struct AnalyticsReasonCount: Codable, Identifiable, Equatable {
    let reason: String
    let count: UInt64

    var id: String { reason }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.reason = try c.decodeIfPresent(String.self, forKey: .reason) ?? "unknown"
        self.count = try c.decodeIfPresent(UInt64.self, forKey: .count) ?? 0
    }
}

struct AnalyticsSummary: Codable, Equatable {
    let hits: UInt64
    let misses: UInt64
    let hitRate: Double
    let opSnapshotHits: UInt64
    let opOndemandHits: UInt64
    let sshHits: UInt64
    let sshMisses: UInt64
    let preauthCount: UInt64
    let bytesServed: Int64
    let activeDays: Int
    let estimatedSavedSeconds: Int64

    enum CodingKeys: String, CodingKey {
        case hits
        case misses
        case hitRate = "hit_rate"
        case opSnapshotHits = "op_snapshot_hits"
        case opOndemandHits = "op_ondemand_hits"
        case sshHits = "ssh_hits"
        case sshMisses = "ssh_misses"
        case preauthCount = "preauth_count"
        case bytesServed = "bytes_served"
        case activeDays = "active_days"
        case estimatedSavedSeconds = "estimated_saved_seconds"
    }

    static let empty = AnalyticsSummary(
        hits: 0, misses: 0, hitRate: 0, opSnapshotHits: 0, opOndemandHits: 0,
        sshHits: 0, sshMisses: 0, preauthCount: 0, bytesServed: 0, activeDays: 0, estimatedSavedSeconds: 0
    )

    init(
        hits: UInt64,
        misses: UInt64,
        hitRate: Double,
        opSnapshotHits: UInt64,
        opOndemandHits: UInt64,
        sshHits: UInt64,
        sshMisses: UInt64,
        preauthCount: UInt64,
        bytesServed: Int64,
        activeDays: Int,
        estimatedSavedSeconds: Int64
    ) {
        self.hits = hits
        self.misses = misses
        self.hitRate = hitRate
        self.opSnapshotHits = opSnapshotHits
        self.opOndemandHits = opOndemandHits
        self.sshHits = sshHits
        self.sshMisses = sshMisses
        self.preauthCount = preauthCount
        self.bytesServed = bytesServed
        self.activeDays = activeDays
        self.estimatedSavedSeconds = estimatedSavedSeconds
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.hits = try c.decodeIfPresent(UInt64.self, forKey: .hits) ?? 0
        self.misses = try c.decodeIfPresent(UInt64.self, forKey: .misses) ?? 0
        self.hitRate = try c.decodeIfPresent(Double.self, forKey: .hitRate) ?? 0
        self.opSnapshotHits = try c.decodeIfPresent(UInt64.self, forKey: .opSnapshotHits) ?? 0
        self.opOndemandHits = try c.decodeIfPresent(UInt64.self, forKey: .opOndemandHits) ?? 0
        self.sshHits = try c.decodeIfPresent(UInt64.self, forKey: .sshHits) ?? 0
        self.sshMisses = try c.decodeIfPresent(UInt64.self, forKey: .sshMisses) ?? 0
        self.preauthCount = try c.decodeIfPresent(UInt64.self, forKey: .preauthCount) ?? 0
        self.bytesServed = try c.decodeIfPresent(Int64.self, forKey: .bytesServed) ?? 0
        self.activeDays = try c.decodeIfPresent(Int.self, forKey: .activeDays) ?? 0
        self.estimatedSavedSeconds = try c.decodeIfPresent(Int64.self, forKey: .estimatedSavedSeconds) ?? 0
    }
}

struct AnalyticsReport: Codable, Equatable {
    let dbPath: String
    let days: Int
    let fromDay: String
    let toDay: String
    let generatedAt: String
    let summary: AnalyticsSummary
    let lifetime: AnalyticsSummary
    let daily: [AnalyticsDailyStat]
    let topCallers: [AnalyticsBreakdownItem]
    let topTargets: [AnalyticsBreakdownItem]
    let missReasons: [AnalyticsReasonCount]
    let eventCount: Int64
    let retentionDays: Int

    enum CodingKeys: String, CodingKey {
        case dbPath = "db_path"
        case days
        case fromDay = "from_day"
        case toDay = "to_day"
        case generatedAt = "generated_at"
        case summary
        case lifetime
        case daily
        case topCallers = "top_callers"
        case topTargets = "top_targets"
        case missReasons = "miss_reasons"
        case eventCount = "event_count"
        case retentionDays = "retention_days"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.dbPath = try c.decodeIfPresent(String.self, forKey: .dbPath) ?? ""
        self.days = try c.decodeIfPresent(Int.self, forKey: .days) ?? 30
        self.fromDay = try c.decodeIfPresent(String.self, forKey: .fromDay) ?? ""
        self.toDay = try c.decodeIfPresent(String.self, forKey: .toDay) ?? ""
        self.generatedAt = try c.decodeIfPresent(String.self, forKey: .generatedAt) ?? ""
        self.summary = try c.decodeIfPresent(AnalyticsSummary.self, forKey: .summary) ?? .empty
        self.lifetime = try c.decodeIfPresent(AnalyticsSummary.self, forKey: .lifetime) ?? .empty
        self.daily = try c.decodeIfPresent([AnalyticsDailyStat].self, forKey: .daily) ?? []
        self.topCallers = try c.decodeIfPresent([AnalyticsBreakdownItem].self, forKey: .topCallers) ?? []
        self.topTargets = try c.decodeIfPresent([AnalyticsBreakdownItem].self, forKey: .topTargets) ?? []
        self.missReasons = try c.decodeIfPresent([AnalyticsReasonCount].self, forKey: .missReasons) ?? []
        self.eventCount = try c.decodeIfPresent(Int64.self, forKey: .eventCount) ?? 0
        self.retentionDays = try c.decodeIfPresent(Int.self, forKey: .retentionDays) ?? 90
    }
}

struct CatalogInfo: Codable, Equatable {
    let vaults: [String]
    let tags: [String]

    init(vaults: [String] = [], tags: [String] = []) {
        self.vaults = vaults
        self.tags = tags
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.vaults = try c.decodeIfPresent([String].self, forKey: .vaults) ?? []
        self.tags = try c.decodeIfPresent([String].self, forKey: .tags) ?? []
    }
}

struct OpReadiness: Codable, Equatable {
    let ready: Bool
    let code: String
    let authMode: String
    let opInstalled: Bool
    let opPath: String
    let appInstalled: Bool
    let appPath: String
    let appRunning: Bool
    let appInitialized: Bool
    let cliIntegrationEnabled: Bool
    let message: String
    let actionHint: String

    enum CodingKeys: String, CodingKey {
        case ready
        case code
        case authMode = "auth_mode"
        case opInstalled = "op_installed"
        case opPath = "op_path"
        case appInstalled = "app_installed"
        case appPath = "app_path"
        case appRunning = "app_running"
        case appInitialized = "app_initialized"
        case cliIntegrationEnabled = "cli_integration_enabled"
        case message
        case actionHint = "action_hint"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.ready = try c.decodeIfPresent(Bool.self, forKey: .ready) ?? true
        self.code = try c.decodeIfPresent(String.self, forKey: .code) ?? "ready"
        self.authMode = try c.decodeIfPresent(String.self, forKey: .authMode) ?? ""
        self.opInstalled = try c.decodeIfPresent(Bool.self, forKey: .opInstalled) ?? false
        self.opPath = try c.decodeIfPresent(String.self, forKey: .opPath) ?? ""
        self.appInstalled = try c.decodeIfPresent(Bool.self, forKey: .appInstalled) ?? false
        self.appPath = try c.decodeIfPresent(String.self, forKey: .appPath) ?? ""
        self.appRunning = try c.decodeIfPresent(Bool.self, forKey: .appRunning) ?? false
        self.appInitialized = try c.decodeIfPresent(Bool.self, forKey: .appInitialized) ?? false
        self.cliIntegrationEnabled = try c.decodeIfPresent(Bool.self, forKey: .cliIntegrationEnabled) ?? false
        self.message = try c.decodeIfPresent(String.self, forKey: .message) ?? ""
        self.actionHint = try c.decodeIfPresent(String.self, forKey: .actionHint) ?? ""
    }
}

struct StatusPayload: Codable, Equatable {
    let version: String
    let daemonVersion: String
    let versionMismatch: Bool
    let running: Bool
    let pid: Int
    let startedAt: String
    let uptimeSeconds: Int64
    let entries: Int
    let totalBytes: Int64
    let inflight: Int
    let hits: UInt64
    let misses: UInt64
    let todayHits: UInt64
    let todayMisses: UInt64
    let socket: String
    let sshAgentSocket: String
    let sshAgentActive: Bool
    let sshAgentKeys: Int
    let sshConfigManaged: Bool
    let sshConfigMode: String
    var sshClient: SSHClientInfo?
    var opPathConflict: String
    let configPath: String
    let realOp: String
    var realOpVersion: String
    let knownOpVersion: String
    var opVersionChanged: Bool
    let opReadiness: OpReadiness?
    let config: CacheConfig
    let snapshot: SnapshotSummary?
    let lastSnapshotEnd: SnapshotEndInfo?
    let catalog: CatalogInfo?
    let preauthProgress: PreauthProgress?
    let items: [CachedItemSummary]
    let hourly: [HourlyBucket]
    let recentEvents: [ActivityEvent]

    enum CodingKeys: String, CodingKey {
        case version
        case daemonVersion = "daemon_version"
        case versionMismatch = "version_mismatch"
        case running
        case pid
        case startedAt = "started_at"
        case uptimeSeconds = "uptime_seconds"
        case entries
        case totalBytes = "total_bytes"
        case inflight
        case hits
        case misses
        case todayHits = "today_hits"
        case todayMisses = "today_misses"
        case socket
        case sshAgentSocket = "ssh_agent_socket"
        case sshAgentActive = "ssh_agent_active"
        case sshAgentKeys = "ssh_agent_keys"
        case sshConfigManaged = "ssh_config_managed"
        case sshConfigMode = "ssh_config_mode"
        case sshClient = "ssh_client"
        case opPathConflict = "op_path_conflict"
        case configPath = "config_path"
        case realOp = "real_op"
        case realOpVersion = "real_op_version"
        case knownOpVersion = "known_op_version"
        case opVersionChanged = "op_version_changed"
        case opReadiness = "op_readiness"
        case config
        case snapshot
        case lastSnapshotEnd = "last_snapshot_end"
        case catalog
        case preauthProgress = "preauth_progress"
        case items
        case hourly
        case recentEvents = "recent_events"
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.version = try c.decodeIfPresent(String.self, forKey: .version) ?? ""
        self.daemonVersion = try c.decodeIfPresent(String.self, forKey: .daemonVersion) ?? ""
        self.versionMismatch = try c.decodeIfPresent(Bool.self, forKey: .versionMismatch) ?? false
        self.running = try c.decodeIfPresent(Bool.self, forKey: .running) ?? false
        self.pid = try c.decodeIfPresent(Int.self, forKey: .pid) ?? 0
        self.startedAt = try c.decodeIfPresent(String.self, forKey: .startedAt) ?? ""
        self.uptimeSeconds = try c.decodeIfPresent(Int64.self, forKey: .uptimeSeconds) ?? 0
        self.entries = try c.decodeIfPresent(Int.self, forKey: .entries) ?? 0
        self.totalBytes = try c.decodeIfPresent(Int64.self, forKey: .totalBytes) ?? 0
        self.inflight = try c.decodeIfPresent(Int.self, forKey: .inflight) ?? 0
        self.hits = try c.decodeIfPresent(UInt64.self, forKey: .hits) ?? 0
        self.misses = try c.decodeIfPresent(UInt64.self, forKey: .misses) ?? 0
        self.todayHits = try c.decodeIfPresent(UInt64.self, forKey: .todayHits) ?? 0
        self.todayMisses = try c.decodeIfPresent(UInt64.self, forKey: .todayMisses) ?? 0
        self.socket = try c.decodeIfPresent(String.self, forKey: .socket) ?? ""
        self.sshAgentSocket = try c.decodeIfPresent(String.self, forKey: .sshAgentSocket) ?? ""
        self.sshAgentActive = try c.decodeIfPresent(Bool.self, forKey: .sshAgentActive) ?? false
        self.sshAgentKeys = try c.decodeIfPresent(Int.self, forKey: .sshAgentKeys) ?? 0
        self.sshConfigManaged = try c.decodeIfPresent(Bool.self, forKey: .sshConfigManaged) ?? false
        self.sshConfigMode = try c.decodeIfPresent(String.self, forKey: .sshConfigMode) ?? ""
        self.sshClient = try c.decodeIfPresent(SSHClientInfo.self, forKey: .sshClient)
        self.opPathConflict = try c.decodeIfPresent(String.self, forKey: .opPathConflict) ?? ""
        self.configPath = try c.decodeIfPresent(String.self, forKey: .configPath) ?? ""
        self.realOp = try c.decodeIfPresent(String.self, forKey: .realOp) ?? ""
        self.realOpVersion = try c.decodeIfPresent(String.self, forKey: .realOpVersion) ?? ""
        self.knownOpVersion = try c.decodeIfPresent(String.self, forKey: .knownOpVersion) ?? ""
        self.opVersionChanged = try c.decodeIfPresent(Bool.self, forKey: .opVersionChanged) ?? false
        self.opReadiness = try c.decodeIfPresent(OpReadiness.self, forKey: .opReadiness)
        self.config = try c.decodeIfPresent(CacheConfig.self, forKey: .config) ?? .defaultValue
        self.snapshot = try c.decodeIfPresent(SnapshotSummary.self, forKey: .snapshot)
        self.lastSnapshotEnd = try c.decodeIfPresent(SnapshotEndInfo.self, forKey: .lastSnapshotEnd)
        self.catalog = try c.decodeIfPresent(CatalogInfo.self, forKey: .catalog)
        self.preauthProgress = try c.decodeIfPresent(PreauthProgress.self, forKey: .preauthProgress)
        self.items = try c.decodeIfPresent([CachedItemSummary].self, forKey: .items) ?? []
        self.hourly = try c.decodeIfPresent([HourlyBucket].self, forKey: .hourly) ?? []
        self.recentEvents = try c.decodeIfPresent([ActivityEvent].self, forKey: .recentEvents) ?? []
    }
}

struct CommandResult: Sendable {
    let exitCode: Int32
    let stdout: String
    let stderr: String
}

private final class LockedDataBox: @unchecked Sendable {
    private let lock = NSLock()
    private var value = Data()

    func set(_ data: Data) {
        lock.lock()
        value = data
        lock.unlock()
    }

    func get() -> Data {
        lock.lock()
        defer { lock.unlock() }
        return value
    }
}

private final class LockedCommandResultBox: @unchecked Sendable {
    private let lock = NSLock()
    private var value: CommandResult?

    func set(_ result: CommandResult) {
        lock.lock()
        value = result
        lock.unlock()
    }

    func get() -> CommandResult? {
        lock.lock()
        defer { lock.unlock() }
        return value
    }
}

@MainActor
final class CacheService: ObservableObject {
    @Published var status: StatusPayload?
    @Published var config: CacheConfig = .defaultValue
    @Published var analytics: AnalyticsReport?
    @Published var analyticsDays: Int = 7
    @Published private(set) var isLoadingAnalytics: Bool = false
    @Published private(set) var isBusy: Bool = false
    @Published var feedbackMessage: String?
    @Published var feedbackIsError: Bool = false
    @Published var launchAtLogin: Bool = false
    @Published var appearanceMode: AppAppearanceMode = .system
    @Published var languageMode: AppLanguageMode = .system
    @Published private(set) var fetchedCatalogVaults: [String] = []
    @Published private(set) var fetchedCatalogTags: [String] = []
    @Published private(set) var isLoadingCatalog: Bool = false
    @Published var showOpSetupGuide: Bool = false
    var skipAutoRefresh: Bool = false

    var availableVaults: [String] {
        var set = Set<String>()
        for v in fetchedCatalogVaults {
            let t = v.trimmingCharacters(in: .whitespacesAndNewlines)
            if !t.isEmpty { set.insert(t) }
        }
        if let cat = status?.catalog {
            for v in cat.vaults {
                let t = v.trimmingCharacters(in: .whitespacesAndNewlines)
                if !t.isEmpty { set.insert(t) }
            }
        }
        if let snap = status?.snapshot, snap.active {
            for item in snap.items {
                let t = item.vaultName.trimmingCharacters(in: .whitespacesAndNewlines)
                if !t.isEmpty { set.insert(t) }
            }
        }
        return set.sorted { $0.localizedCaseInsensitiveCompare($1) == .orderedAscending }
    }

    var availableTags: [String] {
        var set = Set<String>()
        for tag in fetchedCatalogTags {
            let t = tag.trimmingCharacters(in: .whitespacesAndNewlines)
            if !t.isEmpty { set.insert(t) }
        }
        if let cat = status?.catalog {
            for tag in cat.tags {
                let t = tag.trimmingCharacters(in: .whitespacesAndNewlines)
                if !t.isEmpty { set.insert(t) }
            }
        }
        if let snap = status?.snapshot, snap.active {
            for item in snap.items {
                for tag in item.tags {
                    let t = tag.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !t.isEmpty { set.insert(t) }
                }
            }
        }
        return set.sorted { $0.localizedCaseInsensitiveCompare($1) == .orderedAscending }
    }

    private static let appearanceDefaultsKey = "appAppearanceMode"
    private static let languageDefaultsKey = "appLanguageMode"

    var isEnglish: Bool {
        languageMode.resolvedIsEnglish
    }

    @inline(__always)
    func t(_ zh: String, _ en: String) -> String {
        L10n.t(zh, en, en: isEnglish)
    }

    func localizeDaemonText(_ raw: String) -> String {
        L10n.localizeDaemonText(raw, en: isEnglish)
    }

    private var busyCount: Int = 0 {
        didSet { isBusy = busyCount > 0 }
    }
    private var started: Bool = false
    private var observers: [NSObjectProtocol] = []
    private var wsObservers: [NSObjectProtocol] = []
    private var appObservers: [NSObjectProtocol] = []
    private var autoRefreshTask: Task<Void, Never>?
    private var lastRefreshCompletedAt: Date = .distantPast
    private var feedbackClearTask: Task<Void, Never>?
    private var refreshSeq: UInt64 = 0
    private var analyticsSeq: UInt64 = 0
    private var lastAnalyticsFetchedAt: Date = .distantPast
    private var configUpdateSeq: UInt64 = 0
    private var lastConfigTask: Task<Void, Never>?
    private var deletingIDs: Set<String> = []
    private var lastFullOpCheck: Date = .distantPast
    private var detectedRealOpVersion: String?
    private var detectedSSHClient: SSHClientInfo?
    private var detectedOpPathConflict: String = ""
    private var daemonExitSource: DispatchSourceProcess?
    private var watchedDaemonPID: pid_t = 0
    private var intentionalDaemonStop: Bool = false
    private var lastSyncClearTime: Date = .distantPast
    private var wasPreauthRunning: Bool = false
    private var wasSnapshotActive: Bool = false
    private var wasDaemonRunning: Bool = false
    private var scheduledExpiryKey: String = ""
    private var hasPendingExpiryNotification: Bool = true
    private var notifiedEndedAt: String = ""
    var keepDaemonOnTerminate: Bool = false
    private var didCleanTerminate: Bool = false
    private var lastSSHHealAttemptAt: Date = .distantPast
    private var cliBlockedUntil: Date = .distantPast

    private static var hasNotificationBundle: Bool {
        Bundle.main.bundleURL.pathExtension == "app" && Bundle.main.bundleIdentifier != nil
    }

    var isPreauthRunning: Bool {
        status?.preauthProgress?.running == true
    }

    /// Non-nil when 1Password Desktop / CLI / CLI integration is missing or not ready for pre-auth.
    var opSetupIssue: OpReadiness? {
        guard let r = status?.opReadiness, !r.ready else {
            return nil
        }
        return r
    }

    var hasOpSetupIssue: Bool {
        opSetupIssue != nil
    }

    /// Non-nil when the most recent pre-auth snapshot ended unexpectedly (expired or wiped by a mutation)
    /// and no replacement snapshot is currently active.
    var snapshotUnexpectedEnd: SnapshotEndInfo? {
        guard config.enabled,
              status?.running == true,
              status?.snapshot?.active != true,
              !isPreauthRunning,
              let end = status?.lastSnapshotEnd,
              end.kind == "expired" || end.kind == "mutation" else {
            return nil
        }
        return end
    }

    /// True when the SSH Agent proxy is active & intercepting ssh/git, yet holds 0 cached keys
    /// (every ssh/git signature currently falls through to 1Password Touch ID).
    var sshNeedsPreauth: Bool {
        config.enabled &&
            config.sshAgentEnabled &&
            status?.running == true &&
            status?.sshAgentActive == true &&
            (status?.sshAgentKeys ?? 0) == 0 &&
            !isPreauthRunning
    }

    /// True when the menu bar icon should surface a subtle attention dot.
    var needsPreauthAttention: Bool {
        if hasOpSetupIssue {
            return true
        }
        if snapshotUnexpectedEnd != nil {
            return true
        }
        if sshNeedsPreauth && (status?.todayMisses ?? 0) > 0 {
            return true
        }
        return false
    }

    static func shortClockTime(_ iso: String) -> String {
        guard !iso.isEmpty else { return "" }
        let f = ISO8601DateFormatter()
        if let date = f.date(from: iso) {
            let out = DateFormatter()
            out.dateFormat = "HH:mm"
            return out.string(from: date)
        }
        return ""
    }

    var totalCachedCount: Int {
        let snapCount = (status?.snapshot?.active == true) ? (status?.snapshot?.itemCount ?? 0) : 0
        return snapCount + (status?.entries ?? 0)
    }

    /// True when config is in the legacy split state (clear_on_screen_lock=true, preauth_keep_on_lock=true),
    /// where screen lock preserves an active pre-auth snapshot while still shredding ad-hoc entries.
    var isLegacyMixedLockPolicy: Bool {
        config.clearOnScreenLock && config.preauthKeepOnLock
    }

    /// True when ad-hoc / non-snapshot cache entries survive screen lock (i.e. clear_on_screen_lock == false).
    var onDemandSurvivesLock: Bool {
        !config.clearOnScreenLock
    }

    /// Effective keep-on-lock flag for the next Pre-Auth run (preserving legacy mixed mode until unified).
    var unifiedKeepOnLock: Bool {
        !config.clearOnScreenLock || config.preauthKeepOnLock
    }

    /// Effective lock-survival status for an active pre-auth snapshot.
    func snapshotSurvivesLock(_ snap: SnapshotSummary) -> Bool {
        !config.clearOnScreenLock || snap.keepOnLock
    }

    var preauthQuickLabel: String {
        let dur = L10n.formatShortDuration(config.preauthTTLSeconds, en: isEnglish)
        if unifiedKeepOnLock {
            return t("\(dur) · 锁屏后继续生效", "\(dur) · stays active when locked")
        }
        return dur
    }

    func updateUnifiedDuration(_ secs: Int64) async {
        let label = L10n.formatShortDuration(secs, en: isEnglish)
        let hasActive = status?.snapshot?.active == true
        let notice = hasActive
            ? t("缓存有效时长已设为 \(label)（下次授权生效）", "Cache duration set to \(label) (applies next run)")
            : t("缓存有效时长已设为 \(label)", "Cache duration set to \(label)")
        await updateConfig(ttl: "\(secs)", preauthTTL: "\(secs)", notice: notice)
    }

    func updateUnifiedLockPolicy(keepOnLock: Bool) async {
        let notice = keepOnLock
            ? t("已设为锁屏后继续生效（到期自动清空）", "Set to stay active while locked (auto-clears on expiry)")
            : t("已设为锁屏或休眠时立即清空全部缓存", "Set to clear all cached secrets immediately on lock or sleep")
        await updateConfig(clearOnLock: !keepOnLock, preauthKeepOnLock: keepOnLock, notice: notice)
    }

    init() {
        self.launchAtLogin = SMAppService.mainApp.status == .enabled
        if let envApp = ProcessInfo.processInfo.environment["OP_APP_APPEARANCE"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
           let mode = AppAppearanceMode(rawValue: envApp) {
            self.appearanceMode = mode
        } else if let saved = UserDefaults.standard.string(forKey: Self.appearanceDefaultsKey),
                  let mode = AppAppearanceMode(rawValue: saved) {
            self.appearanceMode = mode
        }
        if let envLang = ProcessInfo.processInfo.environment["OP_APP_LANG"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
           !envLang.isEmpty {
            if envLang.hasPrefix("en") {
                self.languageMode = .en
            } else if envLang.hasPrefix("zh") {
                self.languageMode = .zhHans
            }
        } else if let savedLang = UserDefaults.standard.string(forKey: Self.languageDefaultsKey),
                  let mode = AppLanguageMode(rawValue: savedLang) {
            self.languageMode = mode
        }
    }

    func setLanguageMode(_ mode: AppLanguageMode) {
        languageMode = mode
        UserDefaults.standard.set(mode.rawValue, forKey: Self.languageDefaultsKey)
        syncExpiryNotification(status?.snapshot)
    }

    func setAppearanceMode(_ mode: AppAppearanceMode) {
        appearanceMode = mode
        UserDefaults.standard.set(mode.rawValue, forKey: Self.appearanceDefaultsKey)
        applyAppearance()
    }

    func applyAppearance() {
        let target = appearanceMode.nsAppearance
        NSApp?.appearance = target
        for win in NSApp?.windows ?? [] {
            win.appearance = target
        }
    }

    func start() {
        guard !started else { return }
        started = true
        setupSystemEventObservers()
        autoRefreshTask = Task { [weak self] in
            guard let self else { return }
            await self.refresh(checkOpVersion: true)
            // If SSH Agent proxy is enabled, ensure the background daemon is running on app launch.
            if self.config.sshAgentEnabled && self.status?.running != true {
                await self.startDaemon()
            } else if !self.config.sshAgentEnabled && self.status?.sshConfigManaged == true {
                _ = await self.runCLI(["ssh-agent", "restore", "--if-stopped"], timeoutSeconds: 3.0)
                await self.refresh()
            }
            while !Task.isCancelled {
                let ns: UInt64 = self.isPreauthRunning ? 1_000_000_000 : 10_000_000_000
                try? await Task.sleep(nanoseconds: ns)
                guard !Task.isCancelled else { break }
                // Skip if foreground Dashboard/Popover just refreshed recently.
                if Date().timeIntervalSince(self.lastRefreshCompletedAt) >= 4.0 {
                    await self.refresh()
                }
            }
        }
    }

    deinit {
        autoRefreshTask?.cancel()
        daemonExitSource?.cancel()
        for obs in observers {
            DistributedNotificationCenter.default().removeObserver(obs)
        }
        for obs in wsObservers {
            NSWorkspace.shared.notificationCenter.removeObserver(obs)
        }
        for obs in appObservers {
            NotificationCenter.default.removeObserver(obs)
        }
    }

    private func beginBusy() {
        busyCount += 1
        refreshSeq &+= 1
    }

    private func endBusy() {
        busyCount = max(0, busyCount - 1)
    }

    var cliBinaryPath: String {
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        let candidates = [
            "/opt/homebrew/bin/1password-cli-cache",
            "/usr/local/bin/1password-cli-cache",
            "\(home)/.local/bin/1password-cli-cache",
        ]
        for path in candidates where FileManager.default.isExecutableFile(atPath: path) {
            return path
        }
        return "/opt/homebrew/bin/1password-cli-cache"
    }

    var defaultSocketPath: String {
        if let custom = ProcessInfo.processInfo.environment["OP_CACHE_SOCK"], !custom.isEmpty {
            return custom
        }
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        let p = "\(home)/Library/Caches/op-cache/d.sock"
        if p.utf8.count <= 96 {
            return p
        }
        return "/tmp/op-cache-\(getuid())/d.sock"
    }

    var menuBarIconName: String {
        if status?.opVersionChanged == true {
            return "exclamationmark.triangle.fill"
        }
        if !config.enabled {
            return "key.slash"
        }
        if status?.running == true {
            return "key.horizontal.fill"
        }
        return "key.horizontal"
    }

    func refresh(checkOpVersion: Bool = false) async {
        if skipAutoRefresh {
            return
        }
        // Avoid spamming Gatekeeper prompts every 2 seconds if macOS blocked the CLI binary.
        if !checkOpVersion && Date() < cliBlockedUntil {
            return
        }
        refreshSeq &+= 1
        let mySeq = refreshSeq

        let shouldCheckOp = checkOpVersion || Date().timeIntervalSince(lastFullOpCheck) > 1800
        let args = shouldCheckOp ? ["status", "--json"] : ["status", "--json", "--fast"]
        let res = await runCLI(args)

        guard mySeq == refreshSeq else { return }

        guard res.exitCode == 0, let data = res.stdout.data(using: .utf8) else {
            if res.exitCode == 137 {
                cliBlockedUntil = Date().addingTimeInterval(60)
            }
            let errFallback = t("请确认已安装 CLI", "Please verify CLI is installed")
            showFeedback(t("读取状态失败：\(res.stderr.isEmpty ? errFallback : res.stderr)", "Failed to read status: \(res.stderr.isEmpty ? errFallback : res.stderr)"), isError: true)
            return
        }
        cliBlockedUntil = .distantPast
        do {
            var decoded = try JSONDecoder().decode(StatusPayload.self, from: data)
            if shouldCheckOp {
                self.lastFullOpCheck = Date()
                if !decoded.realOpVersion.isEmpty {
                    self.detectedRealOpVersion = decoded.realOpVersion
                }
                if let sc = decoded.sshClient {
                    self.detectedSSHClient = sc
                }
                self.detectedOpPathConflict = decoded.opPathConflict
            } else {
                if let detected = self.detectedRealOpVersion, !detected.isEmpty {
                    // Preserve real op version & upgrade warning across `--fast` polls.
                    decoded.realOpVersion = detected
                    decoded.opVersionChanged = !decoded.knownOpVersion.isEmpty && detected != decoded.knownOpVersion
                }
                if decoded.sshClient == nil {
                    decoded.sshClient = self.detectedSSHClient
                }
                if decoded.opPathConflict.isEmpty && !self.detectedOpPathConflict.isEmpty {
                    decoded.opPathConflict = self.detectedOpPathConflict
                }
            }

            let nowRunning = decoded.preauthProgress?.running == true
            if wasPreauthRunning && !nowRunning {
                if let errMsg = decoded.preauthProgress?.lastError, !errMsg.isEmpty {
                    let lower = errMsg.lowercased()
                    let isCancelled = errMsg.contains("已取消")
                        || lower.contains("authorization prompt dismissed")
                        || lower.contains("user canceled")
                        || lower.contains("user cancelled")
                    let displayMsg = isCancelled ? t("已取消指纹授权", "Fingerprint prompt cancelled") : localizeDaemonText(errMsg)
                    showFeedback(displayMsg, isError: !isCancelled)
                } else if let snap = decoded.snapshot, snap.active {
                    let lockHint = (!decoded.config.clearOnScreenLock || snap.keepOnLock) ? t("，锁屏期间保留", ", kept across screen lock") : ""
                    showFeedback(
                        t("提前授权完成：已缓存 \(snap.itemCount) 条密码\(lockHint)", "Pre-Auth ready: \(snap.itemCount) items cached\(lockHint)"),
                        isError: false
                    )
                }
            }
            let daemonCrashed = wasDaemonRunning && !decoded.running
            let snapshotJustExpired = wasSnapshotActive && decoded.snapshot?.active != true
            wasDaemonRunning = decoded.running
            wasPreauthRunning = nowRunning
            wasSnapshotActive = decoded.snapshot?.active == true
            self.status = decoded
            self.config = decoded.config
            self.launchAtLogin = SMAppService.mainApp.status == .enabled
            self.lastRefreshCompletedAt = Date()
            syncExpiryNotification(decoded.snapshot)
            if snapshotJustExpired, let end = decoded.lastSnapshotEnd, end.kind == "expired" {
                notifySnapshotExpired(end)
            }
            if decoded.running && decoded.pid > 0 {
                updateDaemonExitWatcher(pid: pid_t(decoded.pid))
            } else {
                cancelDaemonExitWatcher()
            }
            if daemonCrashed && decoded.config.sshAgentEnabled {
                // Daemon died unexpectedly: restore default 1Password SSH config & failover socket
                // only if no replacement daemon has already acquired daemon.lock.
                Task { _ = await self.runCLI(["ssh-agent", "restore", "--if-stopped"], timeoutSeconds: 3.0) }
            } else if decoded.running && decoded.config.sshAgentEnabled && (!decoded.sshAgentActive || !decoded.sshConfigManaged) &&
                        Date().timeIntervalSince(lastSSHHealAttemptAt) >= 30.0 {
                // Self-heal: if SSH Agent proxy is enabled and daemon is running but proxy isn't active
                // or ~/.ssh/config lost its managed rule externally, ask daemon to resync.
                lastSSHHealAttemptAt = Date()
                Task { _ = await self.runCLI(["config", "set", "--ssh-agent=true"], timeoutSeconds: 3.0) }
            }
        } catch {
            showFeedback(t("解析状态失败：\(error.localizedDescription)", "Failed to parse status: \(error.localizedDescription)"), isError: true)
        }
    }

    func refreshAnalytics(days: Int? = nil, force: Bool = false) async {
        let targetDays = days ?? analyticsDays
        if targetDays != analyticsDays {
            analyticsDays = targetDays
        }
        if !force,
           let existing = analytics,
           existing.days == targetDays,
           Date().timeIntervalSince(lastAnalyticsFetchedAt) < 5.0 {
            // Invalidate any older in-flight fetch for a different window so it cannot overwrite cached targetDays.
            analyticsSeq &+= 1
            isLoadingAnalytics = false
            return
        }
        if Date() < cliBlockedUntil {
            return
        }

        analyticsSeq &+= 1
        let mySeq = analyticsSeq
        isLoadingAnalytics = true
        defer {
            if mySeq == analyticsSeq {
                isLoadingAnalytics = false
            }
        }

        let res = await runCLI(["stats", "--days=\(targetDays)", "--json"], timeoutSeconds: 5.0)
        guard mySeq == analyticsSeq, targetDays == analyticsDays else { return }
        guard res.exitCode == 0, let data = res.stdout.data(using: .utf8) else {
            return
        }
        if let decoded = try? JSONDecoder().decode(AnalyticsReport.self, from: data) {
            self.analytics = decoded
            self.lastAnalyticsFetchedAt = Date()
        }
    }

    func resetAnalytics(eventsOnly: Bool) async {
        beginBusy()
        defer { endBusy() }

        var args = ["stats", "reset"]
        if eventsOnly {
            args.append("--events-only")
        }
        let res = await runCLI(args, timeoutSeconds: 5.0)
        if res.exitCode != 0 {
            let msg = res.stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            showFeedback(
                msg.isEmpty ? t("清空调用统计失败", "Failed to clear analytics history") : localizeDaemonText(msg),
                isError: true
            )
            return
        }
        await refresh()
        await refreshAnalytics(force: true)
        showFeedback(
            eventsOnly
                ? t("已清空调用明细（已保留每日汇总）", "Cleared detailed events (daily summaries preserved)")
                : t("已清空全部调用统计历史", "Cleared all analytics history"),
            isError: false
        )
    }

    func revealAnalyticsDatabase() {
        let rawPath = analytics?.dbPath ?? ""
        let path: String
        if !rawPath.isEmpty {
            path = rawPath
        } else {
            let home = FileManager.default.homeDirectoryForCurrentUser.path
            path = "\(home)/.local/share/1password-cli-cache/analytics.db"
        }
        let fm = FileManager.default
        if fm.fileExists(atPath: path) {
            NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
            return
        }
        let dir = (path as NSString).deletingLastPathComponent
        if fm.fileExists(atPath: dir) {
            NSWorkspace.shared.open(URL(fileURLWithPath: dir))
            return
        }
        showFeedback(t("尚未生成统计数据库文件", "Analytics database has not been created yet"), isError: false)
    }

    @discardableResult
    func updateConfig(
        enabled: Bool? = nil,
        ttl: String? = nil,
        listTTL: String? = nil,
        inflight: String? = nil,
        maxEntries: Int? = nil,
        clearOnLock: Bool? = nil,
        preauthScope: String? = nil,
        preauthTTL: String? = nil,
        preauthKeepOnLock: Bool? = nil,
        sshAgentEnabled: Bool? = nil,
        sshAgentMode: String? = nil,
        analyticsEnabled: Bool? = nil,
        analyticsRetentionDays: Int? = nil,
        analyticsRecordTargetHint: Bool? = nil,
        snapshotMissPolicy: String? = nil,
        notice: String? = nil
    ) async -> Bool {
        // Optimistically update local config immediately so switches/pickers never bounce or flash.
        var nextConfig = self.config
        if let enabled { nextConfig.enabled = enabled }
        if let ttl, let secs = Self.parseDurationSeconds(ttl) { nextConfig.ttlSeconds = secs }
        if let listTTL, let secs = Self.parseDurationSeconds(listTTL) { nextConfig.listTTLSeconds = secs }
        if let inflight, let secs = Self.parseDurationSeconds(inflight) { nextConfig.inflightTimeoutSeconds = secs }
        if let maxEntries { nextConfig.maxEntries = maxEntries }
        if let clearOnLock { nextConfig.clearOnScreenLock = clearOnLock }
        if let preauthScope { nextConfig.preauthScope = preauthScope }
        if let preauthTTL, let secs = Self.parseDurationSeconds(preauthTTL) { nextConfig.preauthTTLSeconds = secs }
        if let preauthKeepOnLock { nextConfig.preauthKeepOnLock = preauthKeepOnLock }
        if let sshAgentEnabled { nextConfig.sshAgentEnabled = sshAgentEnabled }
        if let sshAgentMode { nextConfig.sshAgentMode = sshAgentMode }
        if let analyticsEnabled { nextConfig.analyticsEnabled = analyticsEnabled }
        if let analyticsRetentionDays { nextConfig.analyticsRetentionDays = analyticsRetentionDays }
        if let analyticsRecordTargetHint { nextConfig.analyticsRecordTargetHint = analyticsRecordTargetHint }
        if let snapshotMissPolicy { nextConfig.snapshotMissPolicy = snapshotMissPolicy }
        self.config = nextConfig

        // Invalidate any in-flight background status poll so stale state cannot overwrite optimistic UI.
        refreshSeq &+= 1
        configUpdateSeq &+= 1
        let myConfigSeq = configUpdateSeq

        var args = ["config", "set"]
        if let enabled { args.append("--enabled=\(enabled ? "true" : "false")") }
        if let ttl { args.append("--ttl=\(ttl)") }
        if let listTTL { args.append("--list-ttl=\(listTTL)") }
        if let inflight { args.append("--inflight=\(inflight)") }
        if let maxEntries { args.append("--max-entries=\(maxEntries)") }
        if let clearOnLock { args.append("--clear-on-lock=\(clearOnLock ? "true" : "false")") }
        if let preauthScope { args.append("--preauth-scope=\(preauthScope)") }
        if let preauthTTL { args.append("--preauth-ttl=\(preauthTTL)") }
        if let preauthKeepOnLock { args.append("--preauth-keep-on-lock=\(preauthKeepOnLock ? "true" : "false")") }
        if let sshAgentEnabled { args.append("--ssh-agent=\(sshAgentEnabled ? "true" : "false")") }
        if let sshAgentMode { args.append("--ssh-agent-mode=\(sshAgentMode)") }
        if let analyticsEnabled { args.append("--analytics=\(analyticsEnabled ? "true" : "false")") }
        if let analyticsRetentionDays { args.append("--analytics-retention-days=\(analyticsRetentionDays)") }
        if let analyticsRecordTargetHint { args.append("--analytics-record-target-hint=\(analyticsRecordTargetHint ? "true" : "false")") }
        if let snapshotMissPolicy { args.append("--snapshot-miss-policy=\(snapshotMissPolicy)") }

        let previousTask = lastConfigTask
        let resultBox = LockedCommandResultBox()
        let task = Task { [weak self] in
            await previousTask?.value
            guard let self else { return }
            let res = await self.runCLI(args)
            resultBox.set(res)
        }
        lastConfigTask = task
        await task.value

        guard let res = resultBox.get() else { return false }
        if res.exitCode != 0 {
            let msg = res.stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            showFeedback(msg.isEmpty ? t("更新配置失败", "Failed to update settings") : localizeDaemonText(msg), isError: true)
            if myConfigSeq == configUpdateSeq {
                await refresh()
            }
            return false
        }
        if myConfigSeq == configUpdateSeq {
            await refresh()
            if let notice {
                showFeedback(notice, isError: false)
            }
        }
        return true
    }

    private static func parseDurationSeconds(_ raw: String) -> Int64? {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if let plain = Int64(s), plain > 0 { return plain }
        var total: Int64 = 0
        var numBuf = ""
        for ch in s {
            if ch.isNumber {
                numBuf.append(ch)
            } else {
                guard let val = Int64(numBuf) else { return nil }
                numBuf = ""
                switch ch {
                case "d": total += val * 86400
                case "h": total += val * 3600
                case "m": total += val * 60
                case "s": total += val
                default: return nil
                }
            }
        }
        if !numBuf.isEmpty { return nil }
        return total > 0 ? total : nil
    }

    func resetConfig() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        detectedRealOpVersion = nil
        let res = await runCLI(["config", "reset"])
        await refresh(checkOpVersion: true)
        if res.exitCode == 0 {
            showFeedback(t("已恢复默认参数", "Restored default settings"), isError: false)
        } else {
            showFeedback(t("恢复默认失败：\(res.stderr)", "Failed to reset: \(res.stderr)"), isError: true)
        }
    }

    func acknowledgeOpVersion() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        detectedRealOpVersion = nil
        let res = await runCLI(["config", "ack-op-version"])
        await refresh(checkOpVersion: true)
        if res.exitCode == 0 {
            showFeedback(t("已确认当前官方 op 版本", "Acknowledged official op version"), isError: false)
        } else {
            showFeedback(t("确认版本失败：\(res.stderr)", "Failed to acknowledge version: \(res.stderr)"), isError: true)
        }
    }

    func deleteEntry(id: String) async {
        guard !deletingIDs.contains(id) else { return }
        deletingIDs.insert(id)
        defer { deletingIDs.remove(id) }
        refreshSeq &+= 1
        let res = await runCLI(["delete", id])
        await refresh()
        if res.exitCode == 0 {
            showFeedback(t("已移出单条缓存", "Removed cached entry"), isError: false)
        } else {
            showFeedback(t("移出失败：\(res.stderr)", "Remove failed: \(res.stderr)"), isError: true)
        }
    }

    func deleteSnapshotItem(id: String, title: String) async {
        guard !deletingIDs.contains(id) else { return }
        deletingIDs.insert(id)
        defer { deletingIDs.remove(id) }
        refreshSeq &+= 1
        let res = await runCLI(["delete-index", id])
        await refresh()
        if res.exitCode == 0 {
            showFeedback(
                t("已移出「\(title)」，下次读取将重新验证指纹", "Removed \"\(title)\" — next read will require Touch ID"),
                isError: false
            )
        } else {
            showFeedback(t("移出失败：\(res.stderr)", "Remove failed: \(res.stderr)"), isError: true)
        }
    }

    func clearCache(silent: Bool = false) async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        cancelExpiryNotification()
        fetchedCatalogVaults = []
        fetchedCatalogTags = []
        let res = await runCLI(["clear"])
        await refresh()
        if !silent {
            if res.exitCode == 0 {
                showFeedback(t("已清空全部缓存", "Cleared all cached secrets"), isError: false)
            } else {
                showFeedback(t("清空失败：\(res.stderr)", "Clear failed: \(res.stderr)"), isError: true)
            }
        }
    }

    func startDaemon() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        let res = await runCLI(["start"])
        await refresh()
        showFeedback(res.exitCode == 0 ? t("后台服务已启动", "Background service started") : t("启动失败：\(res.stderr)", "Start failed: \(res.stderr)"), isError: res.exitCode != 0)
    }

    func stopDaemon() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        intentionalDaemonStop = true
        defer { intentionalDaemonStop = false }
        cancelDaemonExitWatcher()
        cancelExpiryNotification()
        let res = await runCLI(["stop"])
        await refresh()
        showFeedback(res.exitCode == 0 ? t("已停止缓存服务并清空内存", "Caching service stopped & memory cleared") : t("停止失败：\(res.stderr)", "Stop failed: \(res.stderr)"), isError: res.exitCode != 0)
    }

    func restartDaemon() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        intentionalDaemonStop = true
        defer { intentionalDaemonStop = false }
        cancelDaemonExitWatcher()
        cancelExpiryNotification()
        let res = await runCLI(["restart"])
        await refresh()
        showFeedback(res.exitCode == 0 ? t("后台服务已重启", "Background service restarted") : t("重启失败：\(res.stderr)", "Restart failed: \(res.stderr)"), isError: res.exitCode != 0)
    }

    func fixOpPathShim() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        let res = await runCLI(["shim", "install", "--shell"])
        await refresh(checkOpVersion: true)
        if res.exitCode == 0 {
            showFeedback(
                t("已修复终端配置，新开一个终端窗口即可生效", "Terminal setup repaired — open a new terminal window to apply"),
                isError: false
            )
        } else {
            showFeedback(t("修复 PATH 失败：\(res.stderr)", "Failed to update PATH: \(res.stderr)"), isError: true)
        }
    }

    func repairSSHConfigRouting() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        let res = await runCLI(["config", "set", "--ssh-agent=true"])
        await refresh()
        if res.exitCode == 0 {
            showFeedback(t("已恢复 ~/.ssh/config 代理规则", "Restored ~/.ssh/config routing rule"), isError: false)
        } else {
            showFeedback(t("恢复失败：\(res.stderr)", "Repair failed: \(res.stderr)"), isError: true)
        }
    }

    private func updateDaemonExitWatcher(pid: pid_t) {
        guard pid > 0 else {
            cancelDaemonExitWatcher()
            return
        }
        if watchedDaemonPID == pid && daemonExitSource != nil {
            return
        }
        cancelDaemonExitWatcher()
        watchedDaemonPID = pid
        let source = DispatchSource.makeProcessSource(identifier: pid, eventMask: .exit, queue: DispatchQueue.global(qos: .userInitiated))
        source.setEventHandler { [weak self] in
            Task { @MainActor [weak self] in
                guard let self else { return }
                let wasTracked = (self.watchedDaemonPID == pid)
                self.cancelDaemonExitWatcher()
                guard wasTracked, !self.didCleanTerminate, !self.intentionalDaemonStop else { return }
                if self.config.sshAgentEnabled {
                    _ = await self.runCLI(["ssh-agent", "restore", "--if-stopped"], timeoutSeconds: 3.0)
                }
                await self.refresh()
            }
        }
        daemonExitSource = source
        source.resume()
        // If daemon exited in the narrow window before kqueue armed, trigger recovery immediately.
        if Darwin.kill(pid, 0) != 0 && errno == ESRCH {
            cancelDaemonExitWatcher()
            if !didCleanTerminate && !intentionalDaemonStop && config.sshAgentEnabled {
                Task { [weak self] in
                    guard let self else { return }
                    _ = await self.runCLI(["ssh-agent", "restore", "--if-stopped"], timeoutSeconds: 3.0)
                    await self.refresh()
                }
            }
        }
    }

    private func cancelDaemonExitWatcher() {
        daemonExitSource?.cancel()
        daemonExitSource = nil
        watchedDaemonPID = 0
    }

    func loadCatalog(refresh: Bool = true) async {
        guard !isLoadingCatalog else { return }
        isLoadingCatalog = true
        defer { isLoadingCatalog = false }

        if hasOpSetupIssue {
            await self.refresh(checkOpVersion: true)
            if hasOpSetupIssue {
                showOpSetupGuide = true
                return
            }
        }

        var args = ["catalog"]
        if refresh {
            args.append("--refresh")
        }
        let res = await runCLI(args, timeoutSeconds: 125.0)
        if res.exitCode == 0, let data = res.stdout.data(using: .utf8),
           let parsed = try? JSONDecoder().decode(CatalogInfo.self, from: data) {
            fetchedCatalogVaults = parsed.vaults
            fetchedCatalogTags = parsed.tags
            await self.refresh()
            showFeedback(
                t(
                    "已读取 \(parsed.vaults.count) 个保险库 · \(parsed.tags.count) 个标签",
                    "Loaded \(parsed.vaults.count) vault\(parsed.vaults.count == 1 ? "" : "s") · \(parsed.tags.count) tag\(parsed.tags.count == 1 ? "" : "s")"
                ),
                isError: false
            )
            return
        }

        await self.refresh()
        if hasOpSetupIssue {
            showOpSetupGuide = true
            return
        }

        let rawErr = res.stderr.trimmingCharacters(in: .whitespacesAndNewlines)
        if rawErr.contains("已取消") || rawErr.lowercased().contains("cancel") || rawErr.lowercased().contains("dismiss") {
            showFeedback(t("已取消读取", "Cancelled loading list"), isError: false)
        } else {
            let msg = rawErr.isEmpty ? t("读取 1Password 列表失败", "Failed to load 1Password catalog") : localizeDaemonText(rawErr)
            showFeedback(msg, isError: true)
        }
    }

    // MARK: - 1Password Environment Setup Guidance Actions

    func open1PasswordApp() {
        let fm = FileManager.default
        let home = fm.homeDirectoryForCurrentUser.path
        var appURL: URL?
        if let p = status?.opReadiness?.appPath, !p.isEmpty, fm.fileExists(atPath: p) {
            appURL = URL(fileURLWithPath: p)
        } else if let resolved = NSWorkspace.shared.urlForApplication(withBundleIdentifier: "com.1password.1password") {
            appURL = resolved
        } else {
            for candidate in ["/Applications/1Password.app", "\(home)/Applications/1Password.app"] {
                if fm.fileExists(atPath: candidate) {
                    appURL = URL(fileURLWithPath: candidate)
                    break
                }
            }
        }

        guard let url = appURL else {
            open1PasswordDownloadPage(forCLI: false)
            return
        }

        let cfg = NSWorkspace.OpenConfiguration()
        cfg.activates = true
        let code = status?.opReadiness?.code ?? ""
        NSWorkspace.shared.openApplication(at: url, configuration: cfg) { [weak self] _, err in
            Task { @MainActor [weak self] in
                guard let self else { return }
                if let err {
                    self.showFeedback(self.t("打开 1Password 失败：\(err.localizedDescription)", "Failed to open 1Password: \(err.localizedDescription)"), isError: true)
                    return
                }
                switch code {
                case "cli_integration_disabled":
                    self.showFeedback(self.t("已打开 1Password，请前往「设置 (⌘,) → 开发者」开启「与 1Password CLI 集成」", "Opened 1Password. Go to Settings (⌘,) → Developer and enable \"Integrate with 1Password CLI\"."), isError: false)
                case "app_not_setup":
                    self.showFeedback(self.t("已打开 1Password，请先登录账号，再在「设置 → 开发者」开启 CLI 集成", "Opened 1Password. Sign in first, then enable CLI integration in Settings → Developer."), isError: false)
                default:
                    self.showFeedback(self.t("已打开 1Password，解锁后可立即返回一键提前授权", "Opened 1Password. Unlock it and return to Pre-Authorize."), isError: false)
                }
            }
        }
    }

    func open1PasswordDownloadPage(forCLI: Bool = false) {
        let urlStr = forCLI
            ? "https://developer.1password.com/docs/cli/get-started/"
            : "https://1password.com/downloads/mac/"
        if let url = URL(string: urlStr) {
            NSWorkspace.shared.open(url)
        }
    }

    func copyInstallCommand(_ command: String) {
        let pb = NSPasteboard.general
        pb.clearContents()
        pb.setString(command, forType: .string)
        showFeedback(t("已复制命令：\(command)", "Copied: \(command)"), isError: false)
    }

    func recheckEnvironment() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        await refresh(checkOpVersion: true)
        if !hasOpSetupIssue {
            showFeedback(t("1Password 环境已就绪，现在可以一键提前授权", "1Password environment is ready for Pre-Authorization"), isError: false)
        }
    }

    // MARK: - One-Click Pre-Authorization

    func runPreauthWithSavedDefaults(vault: String? = nil, tags: String? = nil, full: Bool = false) async {
        await runPreauth(
            scope: config.preauthScope,
            ttl: "\(config.preauthTTLSeconds)",
            vault: vault,
            tags: tags,
            keepOnLock: unifiedKeepOnLock,
            full: full
        )
    }

    func runPreauth(
        scope: String = "work",
        ttl: String? = "3d",
        vault: String? = nil,
        tags: String? = nil,
        keepOnLock: Bool = true,
        full: Bool = false
    ) async {
        guard !isPreauthRunning && !isBusy else { return }
        beginBusy()
        defer { endBusy() }

        if hasOpSetupIssue || status?.opReadiness == nil {
            await refresh(checkOpVersion: true)
            if hasOpSetupIssue {
                showOpSetupGuide = true
                return
            }
        }

        if Self.hasNotificationBundle {
            Task { _ = try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert]) }
        }

        var args = ["preauth", "--detach", "--scope=\(scope)", "--keep-on-lock=\(keepOnLock ? "true" : "false")"]
        if let ttl, !ttl.isEmpty {
            args.append("--ttl=\(ttl)")
        }
        if let vault = vault?.trimmingCharacters(in: .whitespacesAndNewlines), !vault.isEmpty {
            args.append("--vault=\(vault)")
        }
        if let tags = tags?.trimmingCharacters(in: .whitespacesAndNewlines), !tags.isEmpty {
            args.append("--tags=\(tags)")
        }
        if full {
            args.append("--full")
        }

        let res = await runCLI(args, timeoutSeconds: 8.0)
        if res.exitCode != 0 {
            await refresh(checkOpVersion: true)
            if hasOpSetupIssue {
                showOpSetupGuide = true
            } else {
                let msg = res.stderr.trimmingCharacters(in: .whitespacesAndNewlines)
                showFeedback(msg.isEmpty ? t("启动预授权失败", "Failed to start pre-authorization") : localizeDaemonText(msg), isError: true)
            }
            return
        } else {
            wasPreauthRunning = true
        }
        await refresh()
    }

    func cancelPreauth() async {
        guard !isBusy else { return }
        beginBusy()
        defer { endBusy() }
        wasPreauthRunning = false
        let res = await runCLI(["preauth", "cancel"], timeoutSeconds: 5.0)
        await refresh()
        if res.exitCode == 0 {
            showFeedback(t("已取消预授权", "Pre-authorization cancelled"), isError: false)
        } else {
            showFeedback(t("取消失败：\(res.stderr)", "Cancel failed: \(res.stderr)"), isError: true)
        }
    }

    func stopDaemonAndQuit() {
        keepDaemonOnTerminate = false
        performCleanStopAndRestore()
        NSApplication.shared.terminate(nil)
    }

    /// Removes all shell PATH hooks, shim/env scripts, ~/.ssh/config routing, launch-at-login
    /// registration, and local cache/config directories so users who drag the App to Trash leave
    /// zero residue, then quits the App cleanly.
    func cleanupAllIntegrationsAndQuit() async {
        guard !isBusy else { return }
        beginBusy()
        keepDaemonOnTerminate = false
        didCleanTerminate = true
        cancelDaemonExitWatcher()
        cancelExpiryNotification()

        let stopRes = await runCLI(["stop"], timeoutSeconds: 4.0)
        if stopRes.exitCode != 0 {
            let sock = status?.socket.isEmpty == false ? status!.socket : defaultSocketPath
            _ = Self.sendDirectSocketCommand(sockPath: sock, jsonLine: "{\"op\":\"shutdown\"}\n")
        }
        _ = await runCLI(["ssh-agent", "restore"], timeoutSeconds: 3.0)
        _ = await runCLI(["shim", "uninstall", "--shell"], timeoutSeconds: 4.0)

        try? await SMAppService.mainApp.unregister()
        let bundleID = Bundle.main.bundleIdentifier ?? "com.xiaoquanidea.1password-cli-cache"
        UserDefaults.standard.removePersistentDomain(forName: bundleID)
        UserDefaults.standard.synchronize()

        let fm = FileManager.default
        let home = fm.homeDirectoryForCurrentUser.path
        let legacyOp = "\(home)/.local/bin/op"
        if let dest = try? fm.destinationOfSymbolicLink(atPath: legacyOp),
           dest.contains("1password-cli-cache") {
            try? fm.removeItem(atPath: legacyOp)
        }

        let pathsToRemove = [
            "\(home)/Library/LaunchAgents/com.xiaoquanidea.1password-cli-cache.app.plist",
            "\(home)/Library/Preferences/\(bundleID).plist",
            "\(home)/Library/Caches/op-cache",
            "/tmp/op-cache-\(getuid())",
            "\(home)/.config/1password-cli-cache",
            "\(home)/.local/share/1password-cli-cache",
        ]
        for p in pathsToRemove {
            try? fm.removeItem(atPath: p)
        }

        endBusy()
        NSApplication.shared.terminate(nil)
    }

    func handleAppWillTerminate() {
        guard !keepDaemonOnTerminate else { return }
        if config.sshAgentEnabled {
            // If user quits the App via Cmd+Q / Dock Quit (not "仅退出菜单栏"), cleanly stop daemon
            // (waiting for exit) and restore default 1Password SSH config + failover socket.
            performCleanStopAndRestore()
        } else if status?.running != true && !didCleanTerminate {
            didCleanTerminate = true
            runCLISync(["ssh-agent", "restore", "--if-stopped"])
        }
    }

    private func performCleanStopAndRestore() {
        guard !didCleanTerminate else { return }
        didCleanTerminate = true
        cancelDaemonExitWatcher()
        cancelExpiryNotification()
        // `stop` cleanly shuts down the daemon, waits for exit, restores ~/.ssh/config,
        // and installs the failover symlink with zero race against UnixListener.Close().
        if !runCLISync(["stop"], timeoutSeconds: 3.5) {
            let sock = status?.socket.isEmpty == false ? status!.socket : defaultSocketPath
            _ = Self.sendDirectSocketCommand(sockPath: sock, jsonLine: "{\"op\":\"shutdown\"}\n")
            _ = runCLISync(["ssh-agent", "restore"], timeoutSeconds: 1.5)
        }
    }

    @discardableResult
    private func runCLISync(_ args: [String], timeoutSeconds: Double = 2.0) -> Bool {
        let bin = cliBinaryPath
        guard FileManager.default.isExecutableFile(atPath: bin) else { return false }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: bin)
        process.arguments = args
        process.standardOutput = Pipe()
        process.standardError = Pipe()
        do {
            try process.run()
            let deadline = Date().addingTimeInterval(timeoutSeconds)
            while process.isRunning && Date() < deadline {
                Thread.sleep(forTimeInterval: 0.02)
            }
            if process.isRunning {
                process.terminate()
                return false
            }
            return process.terminationStatus == 0
        } catch {
            return false
        }
    }

    func setLaunchAtLogin(_ enable: Bool) {
        let legacyPlist = "\(FileManager.default.homeDirectoryForCurrentUser.path)/Library/LaunchAgents/com.xiaoquanidea.1password-cli-cache.app.plist"
        try? FileManager.default.removeItem(atPath: legacyPlist)

        do {
            if enable {
                try SMAppService.mainApp.register()
                let st = SMAppService.mainApp.status
                launchAtLogin = (st == .enabled)
                if st == .requiresApproval {
                    showFeedback(t("请在「系统设置 → 通用 → 登录项」中允许本应用开机自启", "Please allow Login Item in System Settings → General → Login Items"), isError: true)
                } else if st == .enabled {
                    showFeedback(t("已开启开机自动启动（登录时静默驻留菜单栏）", "Launch at login enabled (starts quietly in menu bar)"), isError: false)
                } else {
                    showFeedback(t("未能开启开机自启，请在系统设置中检查权限", "Could not enable launch at login. Check System Settings."), isError: true)
                }
            } else {
                try SMAppService.mainApp.unregister()
                launchAtLogin = SMAppService.mainApp.status == .enabled
                showFeedback(t("已关闭开机自动启动", "Launch at login disabled"), isError: false)
            }
        } catch {
            launchAtLogin = SMAppService.mainApp.status == .enabled
            showFeedback(t("设置开机自启失败：\(error.localizedDescription)", "Failed to update launch at login: \(error.localizedDescription)"), isError: true)
        }
    }

    func revealConfigFile() {
        let path = status?.configPath ?? "\(FileManager.default.homeDirectoryForCurrentUser.path)/.config/1password-cli-cache/config.json"
        let fileURL = URL(fileURLWithPath: path)
        if FileManager.default.fileExists(atPath: path) {
            NSWorkspace.shared.activateFileViewerSelecting([fileURL])
        } else {
            let dirURL = fileURL.deletingLastPathComponent()
            try? FileManager.default.createDirectory(at: dirURL, withIntermediateDirectories: true)
            NSWorkspace.shared.open(dirURL)
        }
    }

    // MARK: - Scheduled 15-Minute Expiry Notification (Works Even in Menu-Bar-Only Mode)

    private func syncExpiryNotification(_ snap: SnapshotSummary?) {
        guard Self.hasNotificationBundle else { return }
        guard let snap, snap.active, !snap.expiresAt.isEmpty else {
            cancelExpiryNotification()
            return
        }
        let expiryKey = "\(snap.createdAt)|\(snap.expiresAt)|\(isEnglish)"
        guard expiryKey != scheduledExpiryKey else { return }
        scheduledExpiryKey = expiryKey

        let center = UNUserNotificationCenter.current()
        center.removePendingNotificationRequests(withIdentifiers: ["preauth-expiring"])

        let wallRemaining: Double = {
            if let expDate = ISO8601DateFormatter().date(from: snap.expiresAt) {
                return expDate.timeIntervalSinceNow
            }
            return Double(snap.remainingSeconds)
        }()
        let fireIn = min(wallRemaining, Double(snap.remainingSeconds)) - 900.0
        guard fireIn > 5.0 else { return }

        let content = UNMutableNotificationContent()
        content.title = t("1Password CLI Cache 提前授权即将到期", "1Password CLI Cache Pre-Auth Expiring Soon")
        content.body = t(
            "提前授权的 \(snap.itemCount) 条密码将在约 15 分钟后过期；再点一下「一键提前授权」约 1 秒即可续期。",
            "Your \(snap.itemCount) pre-authorized items expire in ~15 min. Click Pre-Authorize to renew in ~1s."
        )
        let trigger = UNTimeIntervalNotificationTrigger(timeInterval: fireIn, repeats: false)
        let req = UNNotificationRequest(identifier: "preauth-expiring", content: content, trigger: trigger)
        hasPendingExpiryNotification = true
        center.add(req)
    }

    private func notifySnapshotExpired(_ end: SnapshotEndInfo) {
        guard Self.hasNotificationBundle else { return }
        guard !end.endedAt.isEmpty, end.endedAt != notifiedEndedAt else { return }
        notifiedEndedAt = end.endedAt

        let center = UNUserNotificationCenter.current()
        if hasPendingExpiryNotification {
            hasPendingExpiryNotification = false
            center.removePendingNotificationRequests(withIdentifiers: ["preauth-expiring"])
        }

        let content = UNMutableNotificationContent()
        content.title = t("1Password CLI Cache 提前授权已到期", "1Password CLI Cache Pre-Auth Expired")
        content.body = t(
            "内存中缓存的 \(end.itemCount) 条密码与 SSH 密钥已自动销毁，后续调用将重新弹出指纹；点击菜单栏「一键提前授权」可立即恢复。",
            "Your \(end.itemCount) cached secrets & SSH keys were auto-shredded on expiry. Click Pre-Authorize in the menu bar to renew."
        )
        let req = UNNotificationRequest(identifier: "preauth-expired", content: content, trigger: nil)
        center.add(req)
    }

    private func cancelExpiryNotification() {
        scheduledExpiryKey = ""
        guard Self.hasNotificationBundle, hasPendingExpiryNotification else { return }
        hasPendingExpiryNotification = false
        UNUserNotificationCenter.current().removePendingNotificationRequests(withIdentifiers: ["preauth-expiring"])
    }

    // MARK: - Synchronous <1ms Screen Lock / Sleep / Screensaver / Fast-User-Switch Clear

    private func setupSystemEventObservers() {
        let clearDistNames: [NSNotification.Name] = [
            NSNotification.Name("com.apple.screenIsLocked"),
            NSNotification.Name("com.apple.screensaver.didstart"),
        ]
        for name in clearDistNames {
            let obs = DistributedNotificationCenter.default().addObserver(
                forName: name,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                MainActor.assumeIsolated {
                    self?.clearSynchronouslyOnSystemEvent()
                }
            }
            observers.append(obs)
        }

        let unlockObs = DistributedNotificationCenter.default().addObserver(
            forName: NSNotification.Name("com.apple.screenIsUnlocked"),
            object: nil,
            queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                Task { await self.refresh() }
            }
        }
        observers.append(unlockObs)

        let clearWsNames: [NSNotification.Name] = [
            NSWorkspace.willSleepNotification,
            NSWorkspace.sessionDidResignActiveNotification,
        ]
        for name in clearWsNames {
            let obs = NSWorkspace.shared.notificationCenter.addObserver(
                forName: name,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                MainActor.assumeIsolated {
                    self?.clearSynchronouslyOnSystemEvent()
                }
            }
            wsObservers.append(obs)
        }

        let wakeObs = NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.didWakeNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                // Resync expiry notification trigger against real wall clock after macOS sleep.
                self.scheduledExpiryKey = ""
                Task { await self.refresh() }
            }
        }
        wsObservers.append(wakeObs)

        let activeObs = NotificationCenter.default.addObserver(
            forName: NSApplication.didBecomeActiveNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                Task { await self.refresh() }
            }
        }
        appObservers.append(activeObs)
    }

    private func clearSynchronouslyOnSystemEvent() {
        let now = Date()
        guard now.timeIntervalSince(lastSyncClearTime) > 2.0 else { return }
        lastSyncClearTime = now

        // Always send `source: "screen_lock"` so the daemon applies its authoritative
        // `clear_on_screen_lock` and unattended `keep_on_lock` policy even if toggled via CLI.
        let sock = status?.socket.isEmpty == false ? status!.socket : defaultSocketPath
        _ = Self.sendDirectSocketCommand(sockPath: sock, jsonLine: "{\"op\":\"clear\",\"reason\":\"锁屏/休眠自动清空\",\"source\":\"screen_lock\"}\n")
    }

    private nonisolated static func sendDirectSocketCommand(sockPath: String, jsonLine: String) -> Bool {
        let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { return false }
        defer { Darwin.close(fd) }

        var noSigPipe: Int32 = 1
        _ = withUnsafePointer(to: &noSigPipe) {
            setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, $0, socklen_t(MemoryLayout<Int32>.size))
        }

        var tv = timeval(tv_sec: 0, tv_usec: 300_000)
        _ = withUnsafePointer(to: &tv) {
            setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, $0, socklen_t(MemoryLayout<timeval>.size))
        }
        _ = withUnsafePointer(to: &tv) {
            setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, $0, socklen_t(MemoryLayout<timeval>.size))
        }

        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let maxLen = MemoryLayout.size(ofValue: addr.sun_path)
        let bytes = Array(sockPath.utf8)
        guard bytes.count < maxLen else { return false }
        withUnsafeMutableBytes(of: &addr.sun_path) { buf in
            for (i, b) in bytes.enumerated() {
                buf[i] = b
            }
            buf[bytes.count] = 0
        }

        let connRes = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockPtr in
                Darwin.connect(fd, sockPtr, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard connRes == 0 else { return false }

        let payload = Array(jsonLine.utf8)
        var totalWritten = 0
        while totalWritten < payload.count {
            let n = payload.withUnsafeBytes { raw -> Int in
                guard let base = raw.baseAddress else { return -1 }
                return Darwin.write(fd, base.advanced(by: totalWritten), payload.count - totalWritten)
            }
            if n < 0 {
                if errno == EINTR { continue }
                return false
            }
            if n == 0 { return false }
            totalWritten += n
        }

        var ackBuf = [UInt8](repeating: 0, count: 256)
        while true {
            let n = Darwin.read(fd, &ackBuf, ackBuf.count)
            if n < 0 {
                if errno == EINTR { continue }
                return false
            }
            if n == 0 { return false }
            let resp = String(decoding: ackBuf[0..<n], as: UTF8.self)
            return resp.contains("\"ok\"")
        }
    }

    func showFeedback(_ message: String, isError: Bool = false) {
        feedbackMessage = message
        feedbackIsError = isError
        feedbackClearTask?.cancel()
        feedbackClearTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 4_000_000_000)
            guard !Task.isCancelled else { return }
            self?.feedbackMessage = nil
        }
    }

    static func formatShortTTL(_ secs: Int64) -> String {
        if secs < 60 { return "\(secs)s" }
        if secs >= 86400 {
            let d = secs / 86400
            let remH = (secs % 86400) / 3600
            return remH == 0 ? "\(d) 天" : "\(d)天\(remH)h"
        }
        if secs % 3600 == 0 { return "\(secs / 3600)h" }
        if secs < 3600 { return "\(secs / 60)m" }
        let h = secs / 3600
        let m = (secs % 3600) / 60
        return m == 0 ? "\(h)h" : "\(h)h\(m)m"
    }

    private func runCLI(_ args: [String], timeoutSeconds: Double = 6.0) async -> CommandResult {
        let bin = cliBinaryPath
        let isEn = self.isEnglish
        return await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                let process = Process()
                process.executableURL = URL(fileURLWithPath: bin)
                process.arguments = args

                var env = ProcessInfo.processInfo.environment
                let home = FileManager.default.homeDirectoryForCurrentUser.path
                let extraPath = "\(home)/.local/share/1password-cli-cache/bin:\(home)/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
                if let existing = env["PATH"], !existing.isEmpty {
                    env["PATH"] = "\(extraPath):\(existing)"
                } else {
                    env["PATH"] = extraPath
                }
                process.environment = env

                let outPipe = Pipe()
                let errPipe = Pipe()
                process.standardOutput = outPipe
                process.standardError = errPipe

                do {
                    try process.run()
                } catch {
                    continuation.resume(returning: CommandResult(exitCode: 127, stdout: "", stderr: error.localizedDescription))
                    return
                }

                let timeoutItem = DispatchWorkItem {
                    if process.isRunning {
                        let pid = process.processIdentifier
                        process.terminate()
                        DispatchQueue.global().asyncAfter(deadline: .now() + 1.0) {
                            if process.isRunning && pid > 0 {
                                _ = Darwin.kill(pid, SIGKILL)
                            }
                        }
                    }
                }
                DispatchQueue.global().asyncAfter(deadline: .now() + timeoutSeconds, execute: timeoutItem)

                let outBox = LockedDataBox()
                let errBox = LockedDataBox()
                let group = DispatchGroup()

                group.enter()
                DispatchQueue.global(qos: .userInitiated).async {
                    outBox.set(outPipe.fileHandleForReading.readDataToEndOfFile())
                    group.leave()
                }

                group.enter()
                DispatchQueue.global(qos: .userInitiated).async {
                    errBox.set(errPipe.fileHandleForReading.readDataToEndOfFile())
                    group.leave()
                }

                group.wait()
                process.waitUntilExit()
                timeoutItem.cancel()

                let killedBySystem = (process.terminationReason == .uncaughtSignal && process.terminationStatus == SIGKILL)
                let exitCode: Int32 = killedBySystem ? 137 : process.terminationStatus
                var stderrText = String(data: errBox.get(), encoding: .utf8) ?? ""
                if killedBySystem && stderrText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    stderrText = L10n.t(
                        "CLI 被 macOS 拦截（quarantine），请在终端执行：xattr -dr com.apple.quarantine \"$(brew --prefix)/Caskroom/1password-cli-cache\"",
                        "CLI blocked by macOS Gatekeeper (quarantine). Run in Terminal: xattr -dr com.apple.quarantine \"$(brew --prefix)/Caskroom/1password-cli-cache\"",
                        en: isEn
                    )
                }

                continuation.resume(returning: CommandResult(
                    exitCode: exitCode,
                    stdout: String(data: outBox.get(), encoding: .utf8) ?? "",
                    stderr: stderrText
                ))
            }
        }
    }
}
