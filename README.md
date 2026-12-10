# igmeek

Gmeek 的 GitHub 适配层：**编辑器负责写，CLI 负责「校验 → 发布 → 触发构建 → 告诉你成没成」**。

三条设计立场：

1. **不做编辑器** —— 你自己用 VS Code / Neovim / Zed / Obsidian 写，`new` 只建文件（要打开就加 `--edit`）。
2. **不碰本地 git** —— 全程走 GitHub API，本地工作区与站点仓库物理分离，冲突为零。
3. **不做自动发布** —— 必须手动触发，规避账号风控（Gmeek #325 有真实封号案例）。

`init` 只写 `igmeek.toml`、`drafts/`、`posts/`、`closed/`、`images/`、`.igmeek/` 与 `.gitignore` 里的一行，
**不生成 `.vscode/`、不碰任何编辑器配置**。

## 安装

```bash
go install github.com/CJSen/igmeek@latest
# 或下载单文件二进制，无任何前置依赖（不需要 gh，不需要 git）
# 或在源码目录里 make（只编译 igmeek 一个二进制，产物在 ./igmeek）
```

## 五分钟上手

```bash
mkdir ~/blog && cd ~/blog
igmeek init --repo CJSen/cjsen.github.io   # 绑定站点、体检、生成 igmeek.toml、可选拉取历史文章
igmeek new "记一次封号"                     # 只生成 drafts/记一次封号.md，不打开编辑器
igmeek publish                              # 剥离 frontmatter → 传图 → 建 issue → 回写 issue 号（不等构建）
```

`init` 会**先要 token**（环境变量 / 钥匙串 / `~/.config/igmeek/token` 都没有时，先粘贴再问仓库），
仓库地址接受任意写法，统一存成 `owner/name`：

```text
owner/name
https://github.com/owner/name
https://github.com/owner/name.git
https://github.com/owner/name/tree/main
git@github.com:owner/name.git
```

## 命令

| 命令 | 作用 |
|---|---|
| `igmeek init [dir]` | 先要 token，再绑定站点仓库（接受 URL 或 `owner/name`）、体检、生成 `igmeek.toml`、可选拉取历史文章 |
| `igmeek new <标题>` | 只新建 `drafts/标题.md`，**默认不带标签**（正文第一屏留一段提示，发布时自动删除），不打开编辑器（`--edit` 打开，`--stdin` 读正文，`-l` 直接给标签） |
| `igmeek publish [file\|#issue]` | 核心命令：剥离 frontmatter → 传图 → 建/改 issue，**默认不等构建**（`--wait` 才等）；缺标签时会问一次（答 n 就不发），答 y 才建无标签的 issue；成功后醒目提示「关闭草稿、打开新文件」 |
| `igmeek list` | 草稿 / 已发布 / 已下架 / 远端差异（`--draft` `--label` `--status` `--limit` `--sort`） |
| `igmeek pull` | 远端全量同步并分类：已发布→`posts/`、已下架→`closed/`、无标签的 open issue→`drafts/`；同时把仓库标签写进 `igmeek.toml` 的 `[labels]`（`--force` 覆盖本地改动） |
| `igmeek label <n> +随笔 -技术` | 增删标签（缺的标签自动创建），**不触发构建** |
| `igmeek close / reopen <n...>` | 下架 / 重新上线，本地文件跟着搬到 `closed/` 或 `posts/`，**不触发构建** |
| `igmeek pin / unpin <n>` | 置顶 / 取消置顶，**不触发构建** |
| `igmeek build` | 手动全局重建并等待结果（唯一会触发构建的命令） |
| `igmeek doctor` | 站点体检 9 项（含本地文件一致性；`--fix` 建缺失标签、清理失效索引，`--probe-image` 真传 1×1 图验证附件通道） |
| `igmeek whoami` | 当前账号 + 仓库写权限 + owner 判定 |
| `igmeek login` | 粘贴并保存 fine-grained PAT（钥匙串优先，回落 `~/.config/igmeek/token` 0600） |
| `igmeek logout` | 清除本地凭据 |
| `igmeek version [--check]` | 版本 / 检查更新 |
| `igmeek completion <shell>` | 补全脚本 |

帮助里的顺序就是上面这个顺序：建站 → 写 → 发 → 看 → 同步 → 管 → 诊断 → 账号 → 版本。

全局参数：`-C <dir>`、`--repo owner/name`、`--json`、`--dry-run`、`--yes`、`--no-wait`、`--verbose`、`--timeout <sec>`。
管理命令（`label` / `close` / `reopen` / `pin` / `unpin`）现在只改远端、不触发构建，所以 `--no-wait` 只影响
`build`（以及 `publish --wait`）。

## 目录结构

```text
workspace/
├── drafts/   还在写，或远端没加标签（Gmeek 跳过无 label 的 issue，站点上不显示）
├── posts/    已发布：issue 是 open，且至少有一个 label
├── closed/   已下架：issue 已关闭
├── images/
└── .igmeek/
```

`pull` 按 issue 的 `state + labels` 归类，`close` / `reopen` 也会把本地文件一起搬过去。目录名可在
`igmeek.toml` 的 `[paths]` 里改。

## 配置（igmeek.toml）

```toml
[site]
repo = "owner/name"           # init 会把各种 URL 写法统一成这个形状
branch = "main"
url = "https://owner.github.io"

[labels]                      # pull / init 同步远端时自动刷新，可离线查看与复用
available = ["随笔", "技术"]   # 仓库里存在的全部标签
used = ["技术", "随笔"]        # 已发布文章实际用过的标签，用得多的在前
updated_at = "2026-12-10T22:00:00+08:00"
```

标签拉取失败时保留上一份列表，不会写成空。`igmeek` 直接开跑（不带参数）时会在摘要里列出可用标签。

## 本地格式

```markdown
---
title: 记一次封号
labels: [随笔, GitHub]
date: 2026-12-10 20:30     # 改这里 = 改发布时间（转成 Gmeek 的 timestamp 注释）
pin: false
issue:                     # 发布成功后自动回写；同时成为文件名前缀
state: open                # 只读，pull 写入
---

正文从这里开始……
```

- 草稿是 `drafts/标题.md`；发布后变成 `posts/0042-标题.md`；下架后变成 `closed/0042-标题.md`。
- 无 label 的 open issue 拉下来仍是 `drafts/标题.md`（frontmatter 带 `issue: 42`），加上第一个标签后自动归位到 `posts/`。
- `new` 写出来的草稿是 `labels: []`：Gmeek 会跳过无标签的 issue，所以标签必须由作者选，不由模板猜。正文第一屏那段 `<!-- igmeek:no-label -->` 提示是写给作者看的，`publish` 读到就删，绝不会进 issue。
- **issue 号是文件名前缀，路径由身份派生**：同名文章不会互相覆盖，同一篇也不可能出现两个文件。
- `.igmeek/index.json` 只是 URL / state 的缓存，删了也能跑一次 `pull` 重建（身份在 frontmatter 和文件名里）。
- 老工作区会在任何读写命令前自动归位：文件按 `state + labels` 落到 `drafts/`、`posts/` 或 `closed/`，文件名补上 issue 号，正文完全相同的副本删掉；两份内容不同则不猜，只报冲突（`igmeek doctor` 可见）。
- `publish` 必然剥离文件头部 frontmatter；正文中间的 `---` 不受影响。
- 读者不该看见的信息（发布时间、单篇 style/script）只走 `<!-- ##{"timestamp":...}## -->` 魔法注释。
- frontmatter 里的 `labels` 在仓库不存在时会被**自动创建**，并在 stderr 打一行警告告诉你建了哪些（Gmeek 会静默跳过缺 label 的 issue，所以不能放过）。
- `publish` 发现没标签时不再直接报错：先告诉你「发了站点上也看不到」，再问要不要发布无标签的 issue（默认 `N`，非交互 stdin 也按 `N`）。答 n 就打印下一步提示并以退出码 2 退出，正文和远端都不会动；答 y 才建 issue，文件留在 `drafts/`，结果里明白写着「站点上看不到」以及补标签的命令。
- 已在 `igmeek.toml` 配好 `[publish] default_labels` 又不想被打断，用 `--allow-missing`：缺标签时直接用默认标签补上。
- 本地标签为空不代表这篇没有标签：`publish` 会先查远端 issue 的真实标签，远端有就直接沿用（不询问、不改远端），文件按远端标签归位到 `posts/`——这才是「普通 publish」该有的行为。只有远端确实没有标签时才问。
- `publish` 先挑文件、再做布局归位（以前反过来）：归位会把「已有 issue 号 + 标签」的草稿搬进 `posts/`，之后再去 `drafts/` 找待发文件就会扑空。现在挑中的文件会跟着归位走，编辑器里那个旧路径照样会被点名「请关闭」。
- `drafts/` 空了再敲 `igmeek publish` 时，报错会指名最近一篇 `posts/` 或 `closed/` 里的文件，而不是让你重新 `new` 一篇。
- `publish` 的参数既接受裸文件名（在 `drafts/`、`posts/`、`closed/` 里找），也接受**路径**：`posts/0037-标题.md`、`./posts/0037-标题.md`、绝对路径、甚至省略 `.md` 都行——直接复制结果块里打印的那一行即可。
- 发布时以**本次发布的文件**为准：同一 issue 若在别处还留着一份内容不同的旧文件（例如 `drafts/X.md` 与 `posts/0036-X.md` 并存），publish 会把新正文落到规范路径并删掉旧副本，不再只打一行「保留待你确认」让 posts/ 停在上一版。`label` / `close` / `reopen` 不改正文，遇到冲突仍然保守地保留两份。

## 图片

- 只上传正文**真实引用到**的本地图：行内 `![]()`、带 title、`<img src>`、参考式 `[label]: path` 全覆盖；代码围栏与行内 code 内的路径跳过。
- `http(s)://`、`//cdn…`、`data:` 一律视为网络图，不下载不替换（`data:` 会先问你要不要转存）。
- 缓存键是 `{repo}/{sha256}`，命中即不发请求 —— 附件 URL 是服务端生成的 uuid，只能靠内容哈希去重。
- **每传成功一张就落盘**，不等整篇结束：第 9 张失败时，前 8 张已在 `.igmeek/images.json` 里，重跑只补传失败的那几张。
- 图片**内容变了**（同路径 hash 不同）会重新上传，日志里明确写 `内容已变 a.png（3f2a1b8c → 9d4e77f0）`；改文件名、挪目录、换引用写法不会触发重传。
- **图片不随 git 备份**：附件在 GitHub 附件存储，`git clone` 拿不到。`export` 时要一起备份 `.igmeek/images.json`。
- 上传严格串行、≥1s/张；单篇 >20 张提示耗时，当天累计 >100 张警告（该通道与网页上传同源，高频是封号最直接的原因）。
- **瞬时失败自动重试一次**：`5xx`、网络抖动、`429`（按 `Retry-After`，最多等 10 秒）都会重试，并打一行 `· image-3.png 上传遇到 HTTP 502，1 秒后重试一次…`。GitHub 边缘偶尔返回空 body 的 502，以前一次就判死，整篇发布白做；`4xx` 不重试（请求本身错，重试无意义）。仍失败时错误里带**状态码 + 响应片段**，不再是光秃秃的 `upload x.png: server`。
- 每张图都有日志，形如：

```text
· 本地图片 3 张（上传 2，命中缓存 1）
[1/3] 上传 cover.png（1.2 MB）…
[1/3] ✓ cover.png → https://github.com/user-attachments/assets/…（842ms）
[2/3] 复用缓存 arch.svg
[3/3] ✗ broken.png 上传失败
· 图片完成: 上传 2，复用 1
```

## 授权

不注册 OAuth App，不做 Device Flow。`login` 会让你粘贴一个 fine-grained PAT：

| 权限 | 级别 | 缺了会怎样 |
|---|---|---|
| Contents | Read and write | 改 `config.json` 403 |
| Issues | Read and write | 发不出文章 |
| Actions | Read and write | 文章能建，但**站点不更新**（最迷惑的失败） |

classic PAT 请勾 `repo` + `workflow`。token 绝不写进 `igmeek.toml`。

凭据只认 igmeek 自己保存的那一个（`IGMEEK_TOKEN` → 钥匙串 → `~/.config/igmeek/token`），**不会复用 `gh` 的登录态**：借来的 token 无法验证时效，gh 换过 token 的机器上只会得到一个像“PAT 过期”的 `Bad credentials`，误导排查。

## 设计文档

- [`docs/m0-attachment-contract.md`](docs/m0-attachment-contract.md) —— issue 附件上传接口契约（读 gh 源码反推的七个答案）

## 明确不做

`watch`（自动发布）、`tui`、`rm`（删除文章，只做下架）、`preview`、`config *`、`logs`、`mcp`、`upgrade`、任何 `git` 子命令。

## 旧版本

v0.x 的实现保留在 `legacy-v0` 分支。
