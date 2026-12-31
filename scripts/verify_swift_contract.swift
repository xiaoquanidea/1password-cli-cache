import Foundation

// Compiles alongside macos/Sources/CacheService.swift to verify that EVERY real JSON payload
// emitted by `1password-cli-cache status --json` decodes cleanly with zero errors or missing fields.

@main
struct SwiftContractVerifier {
    static func main() {
        guard CommandLine.arguments.count >= 2 else {
            fputs("usage: verify_swift_contract <json-dir>\n", stderr)
            exit(2)
        }
        let dir = CommandLine.arguments[1]
        let fm = FileManager.default
        guard let files = try? fm.contentsOfDirectory(atPath: dir).filter({ $0.hasSuffix(".json") }).sorted(), !files.isEmpty else {
            fputs("no JSON payloads found in \(dir)\n", stderr)
            exit(1)
        }

        let decoder = JSONDecoder()
        var passed = 0
        var failed = 0

        for file in files {
            let path = "\(dir)/\(file)"
            do {
                let data = try Data(contentsOf: URL(fileURLWithPath: path))
                if file.hasPrefix("analytics_") {
                    let report = try decoder.decode(AnalyticsReport.self, from: data)
                    guard report.summary.hits > 0,
                          !report.daily.isEmpty,
                          report.eventCount > 0 else {
                        throw NSError(domain: "Contract", code: 20, userInfo: [NSLocalizedDescriptionKey: "expected populated analytics report"])
                    }
                    print("  [PASS] Swift decode \(file) (days=\(report.days), hits=\(report.summary.hits), daily=\(report.daily.count), callers=\(report.topCallers.count), events=\(report.eventCount))")
                    passed += 1
                    continue
                }
                let payload = try decoder.decode(StatusPayload.self, from: data)
                // Sanity-check key expectations per fixture
                if file.contains("01_stopped") {
                    guard payload.running == false else { throw NSError(domain: "Contract", code: 1, userInfo: [NSLocalizedDescriptionKey: "expected running=false"]) }
                    guard payload.opReadiness?.ready == true, payload.opReadiness?.code == "ready" else {
                        throw NSError(domain: "Contract", code: 11, userInfo: [NSLocalizedDescriptionKey: "expected op_readiness ready in stopped status"])
                    }
                }
                if file.contains("04_preauth_active") {
                    guard payload.snapshot?.active == true,
                          (payload.snapshot?.itemCount ?? 0) >= 2,
                          (payload.snapshot?.items.count ?? 0) >= 2 else {
                        throw NSError(domain: "Contract", code: 2, userInfo: [NSLocalizedDescriptionKey: "expected active snapshot with items"])
                    }
                }
                if file.contains("05_with_ondemand") {
                    guard !payload.items.isEmpty else {
                        throw NSError(domain: "Contract", code: 3, userInfo: [NSLocalizedDescriptionKey: "expected non-empty on-demand items"])
                    }
                }
                print("  [PASS] Swift decode \(file) (ver=\(payload.version), running=\(payload.running), snapItems=\(payload.snapshot?.items.count ?? 0), entries=\(payload.entries), events=\(payload.recentEvents.count))")
                passed += 1
            } catch {
                print("  [FAIL] Swift decode \(file): \(error)")
                failed += 1
            }
        }

        // Also test synthetic op_version_changed + expiring soon + op_readiness payload
        let synthetic = """
        {
          "version": "0.7.0",
          "daemon_version": "0.7.0",
          "running": true,
          "op_version_changed": true,
          "known_op_version": "2.43.0",
          "real_op_version": "2.44.0",
          "op_readiness": {
            "ready": false,
            "code": "cli_integration_disabled",
            "auth_mode": "desktop_app",
            "op_installed": true,
            "op_path": "/opt/homebrew/bin/op",
            "app_installed": true,
            "app_path": "/Applications/1Password.app",
            "app_running": true,
            "app_initialized": true,
            "cli_integration_enabled": false,
            "message": "尚未开启 1Password CLI 集成",
            "action_hint": "请打开 1Password → 设置 → 开发者，开启「与 1Password CLI 集成（Integrate with 1Password CLI）」"
          },
          "snapshot": {
            "active": false,
            "item_count": 0,
            "remaining_seconds": 0,
            "ttl_seconds": 0,
            "keep_on_lock": false,
            "items": []
          },
          "last_snapshot_end": {
            "kind": "expired",
            "reason": "预授权到期自动销毁",
            "ended_at": "2026-12-14T18:00:00+08:00",
            "item_count": 42
          },
          "preauth_progress": {
            "running": false,
            "last_error": "用户取消指纹"
          },
          "recent_events": [
            {
              "timestamp": "2026-12-14T18:05:00+08:00",
              "caller": "ssh",
              "command": "ssh-agent sign",
              "target_hint": "MacBook Pro",
              "outcome": "miss",
              "miss_reason": "no_snapshot",
              "bytes": 0
            },
            {
              "timestamp": "2026-12-14T18:06:00+08:00",
              "caller": "AGY",
              "command": "op item list",
              "target_hint": "vault: BlueIce-Dev",
              "outcome": "blocked",
              "miss_reason": "unknown_vault",
              "bytes": 0
            }
          ]
        }
        """.data(using: .utf8)!
        do {
            let p = try decoder.decode(StatusPayload.self, from: synthetic)
            guard p.opVersionChanged,
                  p.knownOpVersion == "2.43.0",
                  p.realOpVersion == "2.44.0",
                  p.opReadiness?.ready == false,
                  p.opReadiness?.code == "cli_integration_disabled",
                  p.opReadiness?.opInstalled == true,
                  p.opReadiness?.appInstalled == true,
                  p.opReadiness?.appRunning == true,
                  p.opReadiness?.cliIntegrationEnabled == false,
                  p.lastSnapshotEnd?.kind == "expired",
                  p.lastSnapshotEnd?.itemCount == 42,
                  p.preauthProgress?.lastError == "用户取消指纹",
                  p.recentEvents.first?.missReason == "no_snapshot",
                  p.recentEvents.count == 2,
                  p.recentEvents[1].outcome == "blocked",
                  p.recentEvents[1].missReason == "unknown_vault" else {
                throw NSError(domain: "Contract", code: 4, userInfo: [NSLocalizedDescriptionKey: "synthetic mismatch"])
            }
            print("  [PASS] Swift decode synthetic upgrade + op_readiness + last_snapshot_end + miss_reason + error payload")
            passed += 1
        } catch {
            print("  [FAIL] Swift decode synthetic: \(error)")
            failed += 1
        }

        // Verify synthetic minimal AnalyticsReport & legacy CacheConfig analytics defaults
        let syntheticAnalytics = """
        {
          "db_path": "/tmp/analytics.db",
          "days": 7,
          "summary": { "hits": 12, "misses": 3, "hit_rate": 80.0, "op_snapshot_hits": 10, "op_ondemand_hits": 1, "ssh_hits": 1, "estimated_saved_seconds": 24 },
          "daily": [ { "day": "2026-12-30", "hits": 12, "misses": 3, "op_snapshot_hits": 10, "op_ondemand_hits": 1, "ssh_hits": 1 } ],
          "top_callers": [ { "name": "claude", "hits": 10, "misses": 1, "total": 11 } ],
          "miss_reasons": [ { "reason": "no_snapshot", "count": 3 } ],
          "event_count": 15,
          "retention_days": 90
        }
        """.data(using: .utf8)!
        let legacyConfigJSON = """
        { "enabled": true, "ttl_seconds": 14400 }
        """.data(using: .utf8)!
        do {
            let rep = try decoder.decode(AnalyticsReport.self, from: syntheticAnalytics)
            let legacyCfg = try decoder.decode(CacheConfig.self, from: legacyConfigJSON)
            guard rep.days == 7,
                  rep.summary.hits == 12,
                  rep.summary.opSnapshotHits == 10,
                  rep.summary.sshHits == 1,
                  rep.daily.count == 1,
                  rep.topCallers.first?.name == "claude",
                  rep.missReasons.first?.reason == "no_snapshot",
                  legacyCfg.analyticsEnabled == true,
                  legacyCfg.analyticsRetentionDays == 90,
                  legacyCfg.analyticsRecordTargetHint == true,
                  legacyCfg.snapshotMissPolicy == "agents" else {
                throw NSError(domain: "Contract", code: 21, userInfo: [NSLocalizedDescriptionKey: "analytics synthetic/legacy mismatch"])
            }
            print("  [PASS] Swift decode synthetic AnalyticsReport + legacy CacheConfig analytics defaults")
            passed += 1
        } catch {
            print("  [FAIL] Swift decode synthetic analytics: \(error)")
            failed += 1
        }

        // Verify prefixed Layer-2 prompt guard errors translate cleanly in English mode (no mixed Chinese).
        let zhPrefixed = "预授权未完成：未检测到 1Password 桌面端 CLI 集成或已登录账号，请先打开 1Password 登录并在「设置 → 开发者」中开启「与 1Password CLI 集成」"
        let enPrefixed = L10n.localizeDaemonText(zhPrefixed, en: true)
        let hasCJK = enPrefixed.unicodeScalars.contains { (0x4E00...0x9FFF).contains($0.value) }
        if enPrefixed.hasPrefix("Pre-auth failed: ") && !hasCJK {
            print("  [PASS] Swift English localization of prefixed prompt-guard error")
            passed += 1
        } else {
            print("  [FAIL] Swift English localization still mixed: \(enPrefixed)")
            failed += 1
        }

        print("\nSwift Contract Summary: \(passed) passed, \(failed) failed")
        exit(failed == 0 ? 0 : 1)
    }
}
