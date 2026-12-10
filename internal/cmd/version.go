package cmd

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/gh"
)

func (a *App) newVersionCmd() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "版本信息（--check 检查更新）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info := map[string]string{
				"version": Version,
				"commit":  Commit,
				"date":    Date,
				"go":      runtime.Version(),
				"os":      runtime.GOOS + "/" + runtime.GOARCH,
			}
			if !check {
				a.IO.Emit(info, func() {
					a.IO.Printf("igmeek %s (%s, %s, %s)\n", Version, Commit, Date, info["go"])
				})
				return nil
			}
			latest, err := a.latestRelease(cmd.Context())
			if err != nil {
				return err
			}
			info["latest"] = latest
			a.IO.Emit(info, func() {
				a.IO.Printf("igmeek %s (%s)\n", Version, Commit)
				if latest == Version {
					a.IO.Println("已是最新版本")
				} else {
					a.IO.Printf("最新版本: %s\n升级: brew upgrade igmeek 或重新下载\n", latest)
				}
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "检查最新版本")
	return cmd
}

// latestRelease reads the public release API. No token is required for a
// public repo, and a failed check must never break `version`.
func (a *App) latestRelease(ctx context.Context) (string, error) {
	c := gh.New("")
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := c.Get(ctx, "https://api.github.com/repos/CJSen/igmeek/releases/latest", nil)
	if err != nil {
		return "", gh.LocalError("网络不通时可以跳过 --check；不影响本地使用", "检查更新失败: %v", err)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return "", err
	}
	return strings.TrimPrefix(payload.TagName, "v"), nil
}
