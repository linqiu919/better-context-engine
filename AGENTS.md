---
description: Better Context Engine (BCE) 架构红线、回滚安全与视觉基线约束
---

# BCE 项目开发红线

## 1. 检索管线等价红线
- 不得在安全、稳定性、性能或重构任务中顺手改动 `prefilter`、`curate`、`relate`、`astchunker`、打分权重、截断阈值或预算语义；若确需调整检索行为，必须单独拆出并经评测集 A/B 验证。
- 新增或修改任何写 `chunks`/`blobs` 的路径，必须同步失效 `internal/store/pgcache.go`。

## 2. 生产兼容与零停机升级
- **两阶段格式升级**：持久化密文/协议格式变更必须先「读新旧双格式、写保持旧格式」，待确认不再回滚至 N-1 版本后再切换写入（当前写 `enc:v1:`、读兼容 `enc:v1:`/`enc:v2:`）。
- **大表索引异步化**：`snapshot_blobs`、`metrics`、`chunks`、`chunk_postings` 等大表的新索引禁止写进启动同步 schema，必须走 `Postgres.ensureBackgroundIndexes` 以 `CREATE INDEX CONCURRENTLY` 后台构建并自愈 `INVALID` 残留。
- **真实代理链路**：生产流量经 Cloudflare → OpenResty → 容器，修改 `clientIP` / `BCE_TRUSTED_PROXIES` / Cookie / 限流逻辑时必须保持对 Cloudflare 边缘网段与反代链的兼容。
- **无共享令牌**：`ACE_TOKEN` 与 `Store.LatestSnapshot` 已在 v0.3.0 彻底移除，严禁重新引入无主共享令牌或跨租户快照回退。

## 3. 前端视觉基线与加载策略
- 保持 `@geist-ui/core`（含 `GeistProvider`/`CssBaseline`）与 React 17 的既有暖纸 Geist 视觉基线；未经真实浏览器逐页渲染比对，禁止替换底层 UI 组件库或移除全局 Baseline。
- 控制台常规导航页面保持直接导入，避免首次切页 Loading 闪烁；仅对重型独立弹窗（如 `ProjectGraphModal` / `force-graph`）使用 `React.lazy`。

## 4. Go 并发与字符串安全
- 禁止用 `strings.ToLower(s)` 的字节索引去切片原字符串 `s`（非 ASCII 字符可能改变字节长度导致越界或切坏 UTF-8），改用原字节扫描（如 `indexASCIIFold`）或 `utf8` 边界函数。
- 禁止在外层调度与内层批处理之间嵌套竞争同一个有界 channel 信号量（满载死锁）。
