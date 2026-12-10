package cmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CJSen/igmeek/internal/fm"
	"github.com/CJSen/igmeek/internal/fname"
)

func (a *App) newNewCmd() *cobra.Command {
	var labels []string
	var fromStdin, edit bool
	cmd := &cobra.Command{
		Use:   "new <标题>",
		Short: "新建草稿文件（默认不带标签，不自动打开编辑器）",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, cfg, err := a.workspace()
			if err != nil {
				return err
			}
			title := strings.Join(args, " ")
			if strings.TrimSpace(title) == "" && !fromStdin {
				return fmt.Errorf("缺少标题：igmeek new \"记一次封号\"")
			}
			drafts := cfg.DraftsDir(ws)
			if err := os.MkdirAll(drafts, 0o755); err != nil {
				return err
			}
			target := fname.Reserve(drafts, title, ".md")

			// 默认不给标签：Gmeek 会跳过无标签的 issue，标签是作者对外的
			// 一次显式声明，不该由模板替他猜。没有标签时正文第一屏留一段
			// 提示（publish 时自动删除），先写内容也不会忘记补。
			use := labels
			hint := ""
			if len(use) == 0 {
				hint = fm.NoLabelHint(cfg.Labels.Available)
			}
			doc := fm.Doc{
				Title:  title,
				Labels: use,
				Date:   time.Now().Format("2006-01-02 15:04"),
				Extra:  map[string]string{},
				Body:   hint,
			}
			content := doc.Render()

			if fromStdin {
				body, err := io.ReadAll(os.Stdin)
				if err != nil {
					return err
				}
				doc.Body = strings.TrimLeft(string(body), "\n")
				if hint != "" {
					doc.Body = hint + "\n\n" + doc.Body
				}
				content = doc.Render()
			}

			if a.DryRun {
				a.IO.Step("[dry-run] 将创建 %s", fname.Relative(ws, target))
				a.IO.Println(fname.Relative(ws, target))
				return nil
			}
			if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
				return err
			}
			rel := fname.Relative(ws, target)
			a.IO.Step("✓ 已创建 %s", rel)
			if hint != "" {
				a.IO.Step("· 没有标签：正文里有提示，补好 labels 再 igmeek publish（publish 会再问你一次）")
			}

			// Creating a file is the whole job; opening an editor is opt-in
			// (--edit) so scripts and CI never block on a TUI.
			if edit && !fromStdin && !a.JSON {
				if err := openEditor(target); err != nil {
					a.IO.Warnf("打开编辑器失败: %v", err)
				}
			}
			a.IO.Emit(map[string]string{"file": rel, "title": title}, func() {
				a.IO.Println(rel)
				a.IO.Println("编辑完成后: igmeek publish")
			})
			return nil
		},
	}
	cmd.Flags().StringSliceVarP(&labels, "label", "l", nil, "标签，可重复或用逗号分隔")
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "从标准输入读正文，不打开编辑器")
	cmd.Flags().BoolVar(&edit, "edit", false, "创建后用 $EDITOR 打开")
	return cmd
}

// openEditor runs $EDITOR (or $VISUAL), wired to the terminal.
func openEditor(path string) error {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		fields = []string{"vi"}
	}
	args := append(fields[1:], path)
	c := exec.Command(fields[0], args...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

// openBrowser is used by publish -o.
func openBrowser(url string) error {
	var c *exec.Cmd
	switch {
	case fileExists("/usr/bin/open"):
		c = exec.Command("open", url)
	case fileExists("/usr/bin/xdg-open"):
		c = exec.Command("xdg-open", url)
	default:
		return fmt.Errorf("找不到可用的浏览器打开命令")
	}
	return c.Start()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
