# M0：issue 附件上传接口契约

| 项目 | 内容 |
|---|---|
| 依据 | `github.com/cli/cli` 源码（本地 `~/dev/cli`，trunk 分支），核心文件 `internal/attachments/client.go`、`userasset.go`、`references.go` |
| 日期 | 2026-12-10 |
| 结论 | **Plan A 可复刻，且不需要先有 issue** → `publish` 顺序从「建 issue → 传图 → PATCH」简化为「传图 → 建 issue」，只触发一次构建 |

## 一、七个问题的答案

| # | 待确认 | 答案 |
|---|---|---|
| 1 | 作用域 | **repo-scoped**。请求必须带 `repository_id`（REST 的仓库数字 `id`，不是 `owner/name`）。附件归属上传者账号的存储，仓库转让不会带走图片 |
| 2 | 一步还是两步 | **一步**。直接 `POST` 文件字节，没有「先取 upload policy 再传存储」这一跳 |
| 3 | 返回形态 | `201` + `{"url": "https://github.com/user-attachments/assets/<uuid>"}`。URL 不带签名、不带时效参数，可直接长期引用 |
| 4 | 请求头/参数 | 必需 `Content-Type: octet-stream`、`Content-Length`、`Accept: application/vnd.github+json`；查询参数 `name`（文件名）、`content_type`（MIME）、`repository_id` 三者缺一不可 |
| 5 | **是否要求先有 issue** | **不要求**。作用域是仓库，不是 issue → 可以先传图、再建 issue，正文一次性写全 |
| 6 | 大小与分片 | 图片 10 MiB（含）、视频 100 MiB（含，实际上限取决于账号套餐），**无分片**。扩展名白名单：png/jpg/jpeg/gif/webp/svg/mp4/mov/webm |
| 7 | 重试幂等性 | **不幂等**。每次 POST 都生成新 uuid，没有幂等键。重复 POST = 多一份附件垃圾 |

## 二、请求契约

```
POST https://uploads.github.com/user-attachments/assets?name=shot.png&content_type=image%2Fpng&repository_id=123456
Authorization: Bearer github_pat_xxx
Content-Type: application/octet-stream
Accept: application/vnd.github+json
Content-Length: 48213

<文件原始字节>
```

- 上传域是 `uploads.<host>`，不是 `api.<host>`。**GHES 完全不支持**（gh 在发请求前就直接拒绝）。
- 必须显式设置 `Content-Length`；并且在有重定向时提供 `req.GetBody`，否则重定向会重读已被读空的 reader。
- 返回 `201`：

```json
{"url": "https://github.com/user-attachments/assets/9be1c0a4-...."}
```

## 三、错误映射（照抄 gh 的映射，别自己猜）

| 状态 | 真实含义 | 我们给用户的话 |
|---|---|---|
| `404` | **没有仓库写权限**（不是「附件不存在」） | 「附件上传要求对该仓库有写权限：fine-grained token 需勾仓库 + Contents/Issues: Read and write」 |
| `401` | token 失效/过期 | 「重新生成 PAT 后 `igmeek login`」 |
| `422` | 服务端拒绝（体积/类型） | 原样带出服务端 message + 「压缩后再试」 |
| `429` | 限流 | 读 `Retry-After`，并提示「该通道与网页上传同源，高频是封号主因」 |
| `5xx` | 服务端错误 | 可重试，但要先查 sha256 缓存，避免重复附件 |

写权限的判定在 gh 里是 GraphQL 的 `viewerPermission ∈ {ADMIN, MAINTAIN, WRITE}`；我们用 REST `GET /repos/{o}/{r}` 的 `permissions.push/admin/maintain` 作为等价判据。

## 四、对 `publish` 流程的影响（最重要的一条）

原设计（规格 4.5）担心：如果附件必须挂在某个 issue 下，就必须「建 issue（占位）→ 传图 → PATCH」，而 `issues:[edited]` 会再触发一次构建，两次构建得合并。

**M0 结论让这个连锁消失了**：

```
1. 扫描正文 → 逐个 sha256 → 查 .igmeek/images.json
2. 未命中的串行上传（≥1s/张）
3. 全文替换 URL 并自校验无本地残留
4. 一次性 POST/PATCH issue（正文已含最终 URL）
5. 等这一条 issue 事件触发的构建
```

建 issue 只有一次 → 构建只触发一次 → 没有「合并两次触发」的问题。

## 五、必须记住的两个代价

1. **不幂等**。任何「请求可能已成功但客户端超时」的情况，重试都会产生第二份附件。因此重试策略是：先查 sha256 缓存，只有确实没记录才重发；429 按 `Retry-After` 等待，5xx 最多一次重试。
2. **图片不随 git**。附件在上传者账号的附件存储里，`git clone` 拿不到；`export` 必须带上 `.igmeek/images.json`。

## 六、代码落点

| 关注点 | 位置 |
|---|---|
| 上传请求 | `internal/gh/upload.go` → `Client.UploadAsset` |
| 内容类型与体积上限 | `internal/gh/upload.go`（`ContentTypes` / `MaxImageBytes`） |
| sha256 去重缓存 | `internal/store`（`Images`）+ `internal/uploader` |
| 扫描与替换 | `internal/scan` |
