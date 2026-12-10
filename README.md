# igmeek

Gmeek 的 GitHub 适配层：**编辑器负责写，CLI 负责「校验 → 发布 → 触发构建 → 告诉你成没成」**。

三条设计立场：

1. **不做编辑器** —— 调用 `$EDITOR`，兼容 VS Code / Neovim / Zed / Obsidian。
2. **不碰本地 git** —— 全程走 GitHub API，本地工作区与站点仓库物理分离，冲突为零。
3. **不做自动发布** —— 必须手动触发，规避账号风控（Gmeek #325 有真实封号案例）。

## 安装

```bash
go install github.com/CJSen/igmeek@latest
# 或下载单文件二进制，无任何前置依赖（不需要 gh，不需要 git）
```

## 五分钟上手

```bash
mkdir ~/blog && cd ~/blog
igmeek init --repo CJSen/cjsen.github.io   # 绑定站点、体检、生成 igmeek.toml、可选拉取历史文章
igmeek new "记一次封号"                     # 生成 drafts/记一次封号.md 并打开编辑器
igmeek publish                              # 剥离 frontmatter → 传图 → 建 issue → 等构建 → 回写 issue 号
```

## 命令

| 命令 | 作用 |
|---|---|
| `igmeek init [dir]` | 绑定站点仓库、体检 8 项、生成 `igmeek.toml`、配编辑器图片落点、可选拉取历史文章 |
| `igmeek login` | 粘贴并保存 fine-grained PAT（钥匙串优先，回落 `~/.config/igmeek/token` 0600） |
| `igmeek logout` | 清除本地凭据 |
| `igmeek whoami` | 当前账号 + 仓库写权限 + owner 判定 |
| `igmeek doctor` | 站点体检 8 项（`--fix` 建缺失标签，`--probe-image` 真传 1×1 图验证附件通道） |
| `igmeek new <标题>` | 新建 `drafts/标题.md` 并打开 `$EDITOR`（`--stdin` 不打开编辑器） |
| `igmeek publish [file\|#issue]` | 核心命令，见下 |
| `igmeek list` | 草稿 / 已发布 / 远端差异（`--draft` `--label` `--status` `--limit` `--sort`） |
| `igmeek pull` | 远端全量同步到 `posts/`（`--force` 覆盖本地改动） |
| `igmeek close / reopen <n...>` | 下架 / 重新上线 + 触发构建 |
| `igmeek pin / unpin <n>` | 置顶 / 取消置顶 + 触发构建 |
| `igmeek label <n> +随笔 -技术` | 增删标签 + 触发构建 |
| `igmeek build` | 手动全局重建并等待结果 |
| `igmeek version [--check]` | 版本 / 检查更新 |
| `igmeek completion <shell>` | 补全脚本 |

全局参数：`-C <dir>`、`--repo owner/name`、`--json`、`--dry-run`、`--yes`、`--no-wait`、`--verbose`、`--timeout <sec>`。

## 本地格式

```markdown
---
title: 记一次封号
labels: [随笔, GitHub]
date: 2026-12-10 20:30     # 改这里 = 改发布时间（转成 Gmeek 的 timestamp 注释）
pin: false
issue:                     # 发布成功后自动回写，是本地索引主键
state: open                # 只读，pull 写入
---

正文从这里开始……
```

- 文件名 = `标题.md`（sanitize 后），**只是展示层**；索引主键是 `issue` + `.igmeek/index.json`。
- `publish` 必然剥离文件头部 frontmatter；正文中间的 `---` 不受影响。
- 读者不该看见的信息（发布时间、单篇 style/script）只走 `<!-- ##{"timestamp":...}## -->` 魔法注释。

## 图片

- 只上传正文**真实引用到**的本地图：行内 `![]()`、带 title、`<img src>`、参考式 `[label]: path` 全覆盖；代码围栏与行内 code 内的路径跳过。
- `http(s)://`、`//cdn…`、`data:` 一律视为网络图，不下载不替换（`data:` 会先问你要不要转存）。
- 缓存键是 `{repo}/{sha256}`，命中即不发请求 —— 附件 URL 是服务端生成的 uuid，只能靠内容哈希去重。
- **图片不随 git 备份**：附件在 GitHub 附件存储，`git clone` 拿不到。`export` 时要一起备份 `.igmeek/images.json`。
- 上传严格串行、≥1s/张；单篇 >20 张提示耗时，当天累计 >100 张警告（该通道与网页上传同源，高频是封号最直接的原因）。

## 授权

不注册 OAuth App，不做 Device Flow。`login` 会让你粘贴一个 fine-grained PAT：

| 权限 | 级别 | 缺了会怎样 |
|---|---|---|
| Contents | Read and write | 改 `config.json` 403 |
| Issues | Read and write | 发不出文章 |
| Actions | Read and write | 文章能建，但**站点不更新**（最迷惑的失败） |

classic PAT 请勾 `repo` + `workflow`。token 绝不写进 `igmeek.toml`。

## 设计文档

- [`docs/m0-attachment-contract.md`](docs/m0-attachment-contract.md) —— issue 附件上传接口契约（读 gh 源码反推的七个答案）

## 明确不做

`watch`（自动发布）、`tui`、`rm`（删除文章，只做下架）、`preview`、`config *`、`logs`、`mcp`、`upgrade`、任何 `git` 子命令。

## 旧版本

v0.x 的实现保留在 `legacy-v0` 分支。
