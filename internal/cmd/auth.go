package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/CJSen/igmeek/internal/auth"
	"github.com/CJSen/igmeek/internal/gh"
)

const tokenGuide = `需要一个 fine-grained PAT（不建议用账号密码，也不用 OAuth）：

1. 打开 https://github.com/settings/personal-access-tokens/new
2. Token name 填 igmeek，Expiration 建议 90 天或 1 年
3. Repository access 选 "Only select repositories"，勾选你的站点仓库
4. 按下表勾权限（多勾无益，少勾会 403）：
     Content   Read and write   写 config.json
     Issues    Read and write   建/改 issue、打标签、下架
     Actions   Read and write   触发构建（缺它会「文章发了但站点不动」）
     Pages     Read（可选）      探测 Pages 源
5. Generate token，复制以 github_pat_ 开头的字符串

用 classic PAT 的话：勾 repo + workflow 两项，workflow 最常被漏。`

func (a *App) newLoginCmd() *cobra.Command {
	var tokenFlag string
	cmd := &cobra.Command{
		Use:   "login",
		Short: "粘贴并保存 GitHub token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			token := strings.TrimSpace(tokenFlag)
			if token == "" {
				a.IO.Step("%s\n", tokenGuide)
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return gh.LocalError("非交互环境下请用 igmeek login --token <token> 或设置 IGMEEK_TOKEN",
						"没有可读取的交互终端")
				}
				fmt.Fprintf(a.IO.Err, "\n粘贴 token 后回车（输入不回显）: ")
				raw, err := term.ReadPassword(int(os.Stdin.Fd()))
				fmt.Fprintln(a.IO.Err)
				if err != nil {
					return err
				}
				token = strings.TrimSpace(string(raw))
			}
			if token == "" {
				return gh.LocalError("重新运行并粘贴 token", "token 为空")
			}

			login, where, err := a.storeToken(cmd.Context(), token)
			if err != nil {
				return err
			}
			a.IO.Emit(map[string]any{"login": login, "stored": where}, func() {
				a.IO.Printf("已登录为 %s，token 保存在 %s\n", login, where)
				a.IO.Println("下一步: igmeek init <目录> 绑定站点仓库")
			})
			return nil
		},
	}
	cmd.Flags().StringVar(&tokenFlag, "token", "", "直接提供 token（会留在 shell 历史里）")
	return cmd
}

// acquireToken guarantees a usable token before anything else runs. Inline,
// env, keychain and gh are tried in that order; only if all are empty does it
// ask the user to paste one.
func (a *App) acquireToken(ctx context.Context, inline string) error {
	if token := strings.TrimSpace(inline); token != "" {
		_, _, err := a.storeToken(ctx, token)
		return err
	}
	if _, err := auth.Resolve(); err == nil {
		return nil
	}
	if a.Yes || a.JSON || !term.IsTerminal(int(os.Stdin.Fd())) {
		return gh.LocalError("设置 IGMEEK_TOKEN，或用 igmeek init --token <token>（需 Contents / Issues / Actions: Read and write）",
			"没有可用的 GitHub token")
	}
	a.IO.Step("%s\n", tokenGuide)
	fmt.Fprintf(a.IO.Err, "\n粘贴 token 后回车（输入不回显）: ")
	raw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(a.IO.Err)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return gh.LocalError("重新运行并粘贴 token", "token 为空")
	}
	_, _, err = a.storeToken(ctx, token)
	return err
}

// storeToken validates the token against /user, then persists it.
func (a *App) storeToken(ctx context.Context, token string) (string, string, error) {
	c := gh.New(token)
	me, err := c.Me(ctx)
	if err != nil {
		return "", "", err
	}
	where, err := auth.Store(token)
	if err != nil {
		return "", "", gh.LocalError("检查 ~/.config/igmeek 是否可写", "保存 token 失败: %v", err)
	}
	a.IO.Step("✓ 已登录为 %s（token 保存在 %s）", me.Login, where)
	return me.Login, where, nil
}

func (a *App) newLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "清除本地保存的 token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := auth.Delete(); err != nil {
				return gh.LocalError("手动删除 ~/.config/igmeek/token 与钥匙串条目 igmeek",
					"清除凭据失败: %v", err)
			}
			a.IO.Emit(map[string]string{"status": "logged_out"}, func() {
				a.IO.Println("已清除本地凭据（钥匙串与 ~/.config/igmeek/token）")
			})
			return nil
		},
	}
}

func (a *App) newWhoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "当前账号 + 仓库权限自检",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.github()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			me, err := c.Me(ctx)
			if err != nil {
				return err
			}
			out := map[string]any{
				"login":  me.Login,
				"source": string(a.cred.Source),
			}
			repoLine := ""
			ownerLine := ""
			ws, cfg, wsErr := a.workspace()
			if wsErr == nil {
				owner, name, err := a.ownerRepo(cfg)
				if err == nil {
					repo, err := c.Repo(ctx, owner, name)
					if err != nil {
						out["repo_error"] = err.Error()
						repoLine = fmt.Sprintf("仓库:   %s/%s（无法访问）", owner, name)
					} else {
						out["repo"] = repo.FullName
						out["can_write"] = repo.Permissions.CanWrite()
						out["is_owner"] = strings.EqualFold(repo.Owner.Login, me.Login)
						repoLine = fmt.Sprintf("仓库:   %s    写权限: %s", repo.FullName, yesNo(repo.Permissions.CanWrite()))
						if !strings.EqualFold(repo.Owner.Login, me.Login) {
							ownerLine = fmt.Sprintf("警告: 当前账号 %s 不是仓库 owner（%s）。Gmeek 的 workflow 有 `if: owner.id == sender.id`，"+
								"协作者触发的构建会被静默跳过。", me.Login, repo.Owner.Login)
						}
					}
				}
				_ = ws
			}

			a.IO.Emit(out, func() {
				a.IO.Printf("账号:   %s（%s）\n", me.Login, a.cred.Source)
				if repoLine != "" {
					a.IO.Println(repoLine)
				}
				if ownerLine != "" {
					a.IO.Warnf("%s", ownerLine)
				}
				if note := auth.SourceNote(a.cred.Source); note != "" {
					a.IO.Println(note)
				}
				a.IO.Println("说明:   fine-grained token 的写入类权限无法预检，首次发布时才确认")
			})
			return nil
		},
	}
}

func yesNo(b bool) string {
	if b {
		return "有"
	}
	return "无"
}
