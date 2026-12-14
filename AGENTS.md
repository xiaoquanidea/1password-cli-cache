# AGENTS.md — 1password-cli-cache 协作与研发留痕规范

本仓库采用 **Go CLI/Daemon（`cmd/`、`internal/`）+ 原生 SwiftUI macOS App（`macos/`）+ Homebrew Cask（`Casks/`）** 架构。
所有在本仓库工作的 AI Agent 与开发者都必须严格遵守以下开发与留痕流程。

---

## 一、核心铁律（不可绕过）

1. **禁止直接在 `main` 分支修改代码、提交或推送**
   - 任何 Bug 修复、新功能、重构、文档或流程改动，必须通过 **Issue → 方案选型留痕 → 独立分支 → PR → CI + 独立 Agent Review → Squash 合并** 完成。
2. **每一个开发动作必须在 GitHub 留痕**
   - 保证事后查阅任意 Issue / PR 时，都能完整还原：**背景是什么 → 考虑过哪些方案 → 为什么选这个方案 → 改了哪些代码 → 怎么验证的 → 独立审查发现了什么**。
3. **审查记录必须独立且干净专业**
   - 实现代码的 Agent 不得“自审自过”，必须拉起**独立上下文的 Reviewer Subagent**（只读审查角色）核对完整 `gh pr diff` 与关联 Issue。
   - PR Review 评论中**严禁出现**“本账号即 PR 作者无法 Approve”“同账号限制改用 COMMENT”等无关免责措辞；只记录技术结论、审查核对项、阻塞项与非阻塞建议。
4. **安全红线**
   - 严禁在 Issue、PR、Commit、测试或日志中暴露真实 1Password 凭据、SSH 私钥或敏感数据。
   - 开发测试严禁意外触发用户本机真实 Touch ID（不要替用户执行真实 `1password-cli-cache preauth` 或直连真实 1Password 的 `op` 命令）；所有自动化测试必须使用隔离临时 socket 与 mock `op` / mock SSH agent。

---

## 二、标准开发与留痕流程（6 步闭环）

### Step 1：创建 Issue（背景、复现场景与目标留痕）
在动手写任何代码前，先用 `gh issue create` 创建 Issue 并获取编号 `#<N>`，正文必须包含：
- **背景与现象**：为什么要做这件事，遇到了什么异常表现或新需求；
- **复现场景与现场证据**（Bug 类必填）：触发条件、最小复现步骤、脱敏后的日志或 `status`/`doctor` 快照；
- **目标与验收标准**：可验证的完成定义；
- **非目标边界**：明确本次不改什么，防止范围蔓延。

### Step 2：根因分析与方案选型留痕（写代码前发在 Issue 评论中）
在开始改代码之前，用 `gh issue comment <N>` 在该 Issue 下记录诊断与方案决策：
- **根因定位**（Bug 类必填）：明确导致问题的具体代码路径、触发机制或设计缺陷（为什么会出现这个 Bug）；
- **备选方案对比**：列出考虑过的方案及核心取舍（复杂度、风险、性能、可维护性）；
- **最终选型与理由**：明确采用哪个方案、为什么选它；
- **影响与回滚**：涉及的模块、配置/升级兼容性、回滚策略与验证计划。
> 极小的明确修复也需留下简短评论说明根因与修改思路，不可跳过。

### Step 3：切出独立分支并开发验证
1. 确保本地 `main` 为最新，切出语义化分支：
   - 新功能：`feat/<N>-<short-slug>`
   - 修 Bug：`fix/<N>-<short-slug>`
   - 工程/文档/流程：`chore/<N>-<short-slug>`
2. 按方案实现代码并补充对应回归测试（复现 Bug 或覆盖新行为）。
3. 提交前必须完成本地全量验证：
   - 全量测试与契约校验：`make verify-all`（包含 `go test -race -v ./...`、隔离 E2E 与 Swift JSON 契约校验）；
   - 如修改了 `macos/` 下的 SwiftUI 代码，额外运行 `make build-app` 确认编译与签名通过；
   - 如修改了流程 Hook，运行 `bash scripts/test_workflow_hooks.sh`；
   - 运行 `make clean` 确保工作区不残留 `bin/` 或临时文件。

### Step 4：推送分支并创建 PR（改动与验证留痕）
使用 `gh pr create --base main` 创建 PR，正文必须包含：
- `Closes #<N>`（合并后自动关闭关联 Issue）；
- **背景与方案决策**：简述背景并引用 Issue `#<N>` 的方案评论；
- **改动清单**：按文件/模块列出核心变更；
- **配置、兼容性与回滚说明**；
- **验证与测试留痕**：列出实际运行的验证命令与结果摘要。

### Step 5：独立 Agent Review（审查与复审留痕）
1. PR 创建后，拉起**独立上下文的 Reviewer Subagent**（只读模式，不继承实现过程中的主观假设），输入：
   - 关联 Issue `#<N>` 的背景、方案选型评论与验收标准；
   - 当前 PR 的完整 `gh pr diff <PR>` 与 `gh pr view <PR>`。
2. Reviewer 核对重点：
   - 实现是否忠实满足 Issue 的方案选型与全部验收标准；
   - 并发安全（`-race`）、内存清零、双时钟/锁屏/缓存失效边界、兼容性与错误处理；
   - 测试覆盖是否真正复现问题并断言关键行为；
   - 是否夹带无关改动或敏感信息。
3. 将 Reviewer 的结果通过 `gh pr review <PR> --comment` 直接记录在 PR 上，首行必须使用标准格式：
   - 通过：`Review Verdict: APPROVED (commit <7位或完整SHA>)`
   - 需修改：`Review Verdict: CHANGES_REQUESTED (commit <7位或完整SHA>)`
   - 严禁附带任何关于账号权限或无法点 Approve 的无关说明。
4. 若存在阻塞项，修复后推送新提交（不要删除历史审查评论），并由 Reviewer 针对最新 `HEAD` commit 再次复审留痕，直到最新提交获得 `Review Verdict: APPROVED`。

### Step 6：合并、自动关闭 Issue 与本地同步
1. 确认以下条件全部满足：
   - GitHub Actions `CI` 所有必过检查均为绿色；
   - PR 最新 `HEAD` commit 已有独立审查记录 `Review Verdict: APPROVED`。
2. 执行合并（默认 Squash 合并并删除远端分支，自动关闭关联 Issue）：
   ```bash
   gh pr merge <PR> --squash --delete-branch
   ```
3. 切回本地 `main` 并同步：
   ```bash
   git checkout main && git pull --ff-only origin main
   ```

---

## 三、发版策略与 Homebrew Cask 维护

- **合入 PR 不自动发版**：日常变更仅在 PR 阶段触发 `ci.yml` 检查，合入 `main` 不自动发版，避免小步迭代产生碎片版本号。
- **按需正式发版**：
  1. 通过标准 Issue → PR 流程更新 `internal/cache/protocol.go`（`DaemonVersion`）和 `macos/Info.plist`（`CFBundleShortVersionString` / `CFBundleVersion`）；
  2. 合并后通过 `gh workflow run release.yml` 或推送对应 `v<version>` tag 触发 `.github/workflows/release.yml`；
  3. 发版流水线会构建通用二进制与 `.app`、发布 GitHub Release，并自动发起 `chore/homebrew-cask-v<version>` PR 更新 `Casks/1password-cli-cache.rb`。

---

## 四、本地工具与常用命令

- 初始化本地 Git Hook 保护：`make install-hooks`
- 运行全量测试与契约校验：`make verify-all`
- 运行工作流 Hook 回归测试：`bash scripts/test_workflow_hooks.sh`
- 本机安装/部署说明：如本机通过 Homebrew Cask 安装，`/opt/homebrew/bin/1password-cli-cache` 指向 Caskroom 目标文件；`make install-app` 会更新 `/Applications/1Password CLI Cache.app`。
