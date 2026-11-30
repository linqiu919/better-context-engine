# 服务端 Git 仓库使用指南

[English](git-repositories.md) · [README](../README.zh-CN.md)

BCE 在服务端维护远端分支并发布可检索快照。Agent 使用稳定的 `repository_id` 检索最近发布的版本，无需自行维护源码和索引。

## 配置与导入

1. 设置 `BCE_GIT_ENABLED=true`，并在服务端安装 Git 和 `openssh-client`；Docker 镜像已包含两者。需要持久化时使用 PostgreSQL，内存存储的数据不会跨重启保留。
2. 在 **Git 管理** 中添加 HTTP、HTTPS 或 SSH 仓库地址，无需配置域名或 IP 白名单。按下文配置凭据后，可点击 **测试连接** 检查访问是否正常，查看分支数量和默认分支。保存后点击 **导入分支**，在分支下拉框内输入搜索并选择分支。
3. 选择仅手动同步，或每 5、15、60 分钟同步。导入的分支会出现在 **我的项目** 中，统一管理同步、查看图谱。下拉框会标记已导入分支，不会重复创建项目。打开项目 **详情** 管理同步，在其中的 **HTTP 接入** 页签复制包含仓库 ID 的请求示例；通过侧栏 **检索调试** 测试检索。

凭据经 `BCE_ENCRYPTION_KEY` 加密保存在 PostgreSQL，接口不会返回密钥。源地址创建后不可修改；使用其他远端需新建配置。轮换凭据不会改变源的身份。

### 地址与凭据

请复制 Git 平台提供的克隆地址。以下均为占位示例，每种形式末尾的 `.git` 都可省略。

| 传输 | 示例 | 凭据 |
| :--- | :--- | :--- |
| HTTP | `http://git.example.com/team/project` | 可选用户名及 PAT，或服务端支持的密码 |
| HTTPS | `https://git.example.com/team/project.git` | 可选用户名及 PAT，或服务端支持的密码 |
| SSH scp 风格 | `git@git.example.com:team/project.git` | 无口令私钥 |
| SSH URL | `ssh://git@git.example.com:2222/team/project` | 无口令私钥 |

HTTP(S) 公开仓库无需凭据。在 **访问令牌（PAT）或密码** 中填入只读 PAT 即可，认证用户名可选，仅提供令牌时默认使用 `oauth2`。若提供商要求指定用户名，包括密码或部署令牌认证场景，可显式填写。令牌需具备目标仓库的读取权限；GitLab 使用 `read_repository` 权限。企业统一登录可能还要求组织授权或管理员审批。浏览器登录态不会自动提供 Git 凭据；密码仅在 Git 服务允许时可用。

HTTP(S) 初始请求的重定向由 Git 处理（`http.followRedirects=initial`），凭据不得跨 origin（协议、主机或端口）转发。仓库地址不得包含密码或令牌。拒绝本地路径、`file`/`ext` 传输以及命令或选项注入。

SSH 在私钥字段中粘贴完整的无口令私钥。API 复用加密存储、只写不读的 `credential_token` 字段保存私钥。SSH 登录用户名取自仓库地址，省略时默认 `git`，`credential_username` 不覆盖它。BCE 仅将私钥写入任务专属的 `0600` 文件，操作结束后删除；不继承宿主 SSH agent 或 SSH 配置，也不启用 agent 转发。

SSH 主机密钥保存在 Git 临时根目录（`BCE_GIT_TEMP_DIR`）下由应用管理的持久 `known_hosts` 中。`StrictHostKeyChecking=accept-new` 接受首次遇到的密钥，拒绝已变更的密钥。该文件跨任务保留；若需跨重启或容器替换保留信任记录，应持久化此目录。主机密钥变更时，先通过可信渠道核实新密钥，再更新对应条目。任务清理删除临时对象和私钥，保留 `known_hosts`。

### 测试与更新凭据

连接测试仅读取远端引用，不保存配置、不导入代码、不创建同步任务。编辑配置时，凭据留空使用已保存的令牌或私钥；勾选 **清空已保存的凭据** 则不使用原凭据进行测试。修改地址或凭据后，旧测试结果自动清除。连接测试可取消。**刷新列表** 重新读取已保存的配置；拉取并索引代码请使用项目中的 **立即同步**。

控制台调用 `POST /api/v1/git-sources/test`，传入 `remote_url`，以及可选的 `credential_username`、`credential_token`，返回 `branch_count`、`default_branch`。编辑测试使用 `POST /api/v1/git-sources/{id}/test`：地址不可修改，省略凭据表示保留已保存值，令牌为 null 表示仅本次测试清空。PATCH 保存时，省略 `credential_token` 表示保持，null 或空字符串表示清除，非空值表示替换；该语义同时适用于 HTTP 令牌和 SSH 私钥。两种测试接口复用控制台登录与 CSRF 校验、1 分钟超时，以及每用户每分钟 10 次的分支查询限制。测试成功且分支为零表示仓库可访问但暂无可导入分支；超过分支数量或响应限制时返回错误，不将部分结果当作总数。

每个导入分支都是独立的 Git 项目。MCP 上传的同名同分支项目独立存在，不会覆盖其快照。

## 通过 HTTP 检索

将 `BCE_BASE_URL` 设置为部署地址，`BCE_TOKEN` 设置为仓库归属用户在账户设置中生成的个人 ACE Token。将 `repo_example` 替换为导入分支的仓库 ID。

```bash
curl "$BCE_BASE_URL/agents/codebase-retrieval" \
  -H "Authorization: Bearer $BCE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"repository_id":"repo_example","information_request":"身份认证逻辑在哪里实现？","max_output_length":0}'
```

响应包含 `repository_id`、`snapshot_id`、完整 commit 和 `formatted_retrieval`。检索读取已发布快照，不创建或修改 MCP checkpoint。

| 场景 | 行为 |
| :--- | :--- |
| 首次尚未发布快照 | 返回 `409`，等待首次同步成功 |
| 仓库不存在或属于其他用户 | 返回 `404` |
| 使用共享部署令牌 | 无法检索托管仓库，需使用归属用户的个人令牌 |
| `repository_id` 与客户端 blob、checkpoint 或项目元数据混用 | 请求无效，应选择一种检索模式 |

控制台 inspect 继续发送 `snapshot_id`、`query`、`max_output_length`。原项目列表接口行为保持兼容，通过 `?include_git=true` 同时获取 Git 项目。

“我的项目”中，Git 与 MCP 项目均提供 **HTTP 接入**，可复制对应请求。MCP 复用同一端点，使用 `blobs.checkpoint_id` 指定已有快照，无需再次上传源码；请保留示例中的 `project_name` 和 `git` 分支信息。该模式沿用工作区协议，会更新项目活动及个人 checkpoint。MCP 后续上传后，请重新获取最新 checkpoint；Git 的 `repository_id` 则始终指向最新发布版本。

```json
{"blobs":{"checkpoint_id":"ckpt_example"},"project_name":"my-project","git":{"branch":"main","worktree":false},"information_request":"身份认证逻辑在哪里实现？","max_output_length":0}
```

## 浏览同步记录

项目详情中的 **同步记录** 按时间倒序显示，每页 20 条，支持上一页、下一页和回到最新。只有打开该页签时才加载记录；同步期间仅最新一页自动刷新，浏览旧页不会被新任务打断。失败详情按需展开。

`GET /api/v1/repositories/{id}/sync-jobs` 复用控制台登录与项目权限。可选 `limit` 为 1–100，默认 20；响应保留 `jobs`，新增 `next_cursor`。非空时，将其原样作为下一次请求的 `cursor`，并保持同一仓库与页大小；空值表示没有更多记录。游标按创建时间与任务 ID 排序，避免新任务插入导致翻页偏移。

分页限制单次读取量，不自动删除任务历史。下文 24 小时保留期只适用于旧快照，不适用于同步记录。

## 同步与配额

同步固定一个 commit，准备词法索引，再原子发布快照；向量随后异步补齐。同步失败时，上次发布的版本仍可检索。使用 PostgreSQL 时，排队任务可跨重启恢复；中断的运行任务安全失败后可重试。调度器支持一个数据库对应一个 BCE 服务实例。

MCP 与 Git 共用账户存储额度。已接受的 MCP 上传会保留容量预留，直到检索归档时按去重后的内容归属结算；未归档预留 24 小时后由额度检查或垃圾回收清理。MCP 空批次和重传仍按请求计算每日上传次数；Git 无新增持有内容的同步不计上传次数。关闭 Git 功能后，启动时仍会结算中断任务，释放未消费预留。

历史已发布快照保留 24 小时，物理回收至少留出 10 分钟供在途检索完成。

## 资源与传输限制

支持 HTTP、HTTPS 和 SSH（scp 风格及 `ssh://`）。禁用 hooks、递归子模块、LFS 下载、继承的系统/用户 credential helper 及任意 remote helper。Git 与 SSH 使用隔离的配置和环境。HTTPS 保持 TLS 验证；私有 CA 应配置到系统信任链。

| 资源 | 单次同步上限 |
| :--- | :--- |
| 树条目 | 50,000 个 |
| 可索引文本文件 | 20,000 个 |
| 单文件大小 | 1 MiB |
| 文本合计 | 200 MiB |
| 临时空间 | 1 GiB 预算，每 50 ms 检查 |

超过总资源限制则同步失败。临时 Git 对象包含明文源码直至清理，应限制服务端临时目录的访问权限。可通过 `BCE_GIT_TEMP_DIR` 指定专用目录，并发与超时配置见 [README 配置表](../README.zh-CN.md#配置项)。

## 升级与停用

数据库采用增量迁移，启动时自动执行，升级前先备份。

设置 `BCE_GIT_ENABLED=false` 可关闭 Git 管理与同步，MCP 和已发布快照检索继续可用。

回退旧服务端时，应先停止当前版本并恢复升级前的数据库备份，因为旧版本不认识 Git 归属与保留规则。恢复备份会丢弃备份之后的写入。不要让新旧版本同时连接同一数据库。
