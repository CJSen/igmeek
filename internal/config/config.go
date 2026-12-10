package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const FileName = "igmeek.toml"

type Site struct {
	Repo         string `toml:"repo"`
	Branch       string `toml:"branch"`
	URL          string `toml:"url"`
	Author       string `toml:"author"`
	LastSyncedAt string `toml:"last_synced_at"`
}

type Publish struct {
	DefaultLabels    []string `toml:"default_labels"`
	LabelsAutoCreate bool     `toml:"labels_auto_create"`
	WaitTimeout      int      `toml:"wait_timeout"`
}

type Paths struct {
	Drafts string `toml:"drafts"`
	Posts  string `toml:"posts"`
	// Closed keeps the articles whose issue was closed: still yours, no longer
	// on the site. Separating them is what makes "下架" visible locally.
	Closed string `toml:"closed"`
	Images string `toml:"images"`
}

type Image struct {
	Host string `toml:"host"`
}

// Labels mirrors the repository's label set into igmeek.toml so users can see
// and reuse them offline. Refreshed by pull / init when history is synced.
type Labels struct {
	// Available is every label that exists in the repo.
	Available []string `toml:"available,omitempty"`
	// Used is every label actually seen on a synced issue, most used first.
	Used      []string `toml:"used,omitempty"`
	UpdatedAt string   `toml:"updated_at,omitempty"`
}

type Config struct {
	Site    Site    `toml:"site"`
	Publish Publish `toml:"publish"`
	Paths   Paths   `toml:"paths"`
	Labels  Labels  `toml:"labels"`
	Image   Image   `toml:"image"`

	// Path is where this config was loaded from; empty when defaults only.
	Path string `toml:"-"`
}

func Default() *Config {
	return &Config{
		Site:    Site{Branch: "main"},
		Publish: Publish{DefaultLabels: []string{"随笔"}, WaitTimeout: 180},
		Paths:   Paths{Drafts: "drafts", Posts: "posts", Closed: "closed", Images: "images"},
		Image:   Image{Host: "github-attachments"},
	}
}

// NormalizeRepoSpec turns any of the shapes people actually paste into
// "owner/name":
//
//	owner/name
//	https://github.com/owner/name
//	https://github.com/owner/name.git
//	https://github.com/owner/name/tree/main
//	github.com/owner/name
//	git@github.com:owner/name.git
func NormalizeRepoSpec(spec string) (string, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", errors.New("仓库为空")
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "/")
	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimSuffix(s, "/")

	switch {
	case strings.HasPrefix(s, "git@"):
		i := strings.Index(s, ":")
		if i < 0 {
			return "", fmt.Errorf("无法从 %q 里解析出 owner/name", spec)
		}
		s = s[i+1:]
	case strings.Contains(s, "://"):
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("无法解析仓库地址 %q: %v", spec, err)
		}
		s = u.Path
	default:
		s = strings.TrimPrefix(s, "www.github.com/")
		s = strings.TrimPrefix(s, "github.com/")
	}

	var parts []string
	for _, p := range strings.Split(s, "/") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 2 {
		return "", fmt.Errorf("仓库格式应为 owner/name 或 https://github.com/owner/name，当前为 %q", spec)
	}
	owner, name := parts[0], parts[1]
	if strings.ContainsAny(owner+name, " \t?#") {
		return "", fmt.Errorf("仓库名 %q 含有非法字符", spec)
	}
	return owner + "/" + name, nil
}

// OwnerRepo splits site.repo into its two halves, accepting any supported
// spelling of the repository address.
func (c *Config) OwnerRepo() (string, string, error) {
	if c.Site.Repo == "" {
		return "", "", errors.New("未配置 site.repo")
	}
	spec, err := NormalizeRepoSpec(c.Site.Repo)
	if err != nil {
		return "", "", err
	}
	owner, name, _ := strings.Cut(spec, "/")
	return owner, name, nil
}

// SiteURL returns the configured site URL, falling back to the GitHub Pages
// address derived from the repo owner.
func (c *Config) SiteURL() string {
	if c.Site.URL != "" {
		return strings.TrimSuffix(c.Site.URL, "/")
	}
	owner, name, err := c.OwnerRepo()
	if err != nil {
		return ""
	}
	if strings.EqualFold(name, strings.ToLower(owner)+".github.io") {
		return "https://" + strings.ToLower(owner) + ".github.io"
	}
	return "https://" + strings.ToLower(owner) + ".github.io/" + name
}

func (c *Config) Branch() string {
	if c.Site.Branch == "" {
		return "main"
	}
	return c.Site.Branch
}

// FindWorkspace walks up from start looking for igmeek.toml.
func FindWorkspace(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("当前目录不在 igmeek 工作区内（找不到 " + FileName + "），先运行 igmeek init")
		}
		dir = parent
	}
}

// Load reads the workspace config. A missing file yields defaults plus Path set
// to the expected location so callers can report it.
func Load(workspace string) (*Config, error) {
	cfg := Default()
	globalPath := GlobalConfigPath()
	if globalPath != "" {
		if err := merge(cfg, globalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	localPath := filepath.Join(workspace, FileName)
	if err := merge(cfg, localPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if _, err := os.Stat(localPath); err == nil {
		cfg.Path = localPath
	}
	return cfg, nil
}

func merge(cfg *Config, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return toml.Unmarshal(data, cfg)
}

// Save writes the config back atomically-ish (write then rename).
func (c *Config) Save(workspace string) error {
	path := filepath.Join(workspace, FileName)
	data, err := toml.Marshal(c)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// GlobalConfigPath is ~/.config/igmeek/config.toml. XDG is honoured so the
// path matches gh's own convention on macOS (gh also uses ~/.config).
func GlobalConfigPath() string {
	return filepath.Join(ConfigHome(), "igmeek", "config.toml")
}

// ConfigHome is $XDG_CONFIG_HOME or ~/.config.
func ConfigHome() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".config")
}

// StateDir is the workspace's .igmeek directory.
func (c *Config) StateDir(workspace string) string {
	return filepath.Join(workspace, ".igmeek")
}

func (c *Config) DraftsDir(workspace string) string { return filepath.Join(workspace, c.Paths.Drafts) }
func (c *Config) PostsDir(workspace string) string  { return filepath.Join(workspace, c.Paths.Posts) }
func (c *Config) ImagesDir(workspace string) string { return filepath.Join(workspace, c.Paths.Images) }

// ClosedDir is where closed issues live locally. An older igmeek.toml has no
// [paths] closed key, so the zero value falls back to "closed" instead of the
// workspace root.
func (c *Config) ClosedDir(workspace string) string {
	if c.Paths.Closed == "" {
		return filepath.Join(workspace, "closed")
	}
	return filepath.Join(workspace, c.Paths.Closed)
}

// ArticleDirs is every directory that can hold an article file, in display
// order: drafts first, then live posts, then archived ones.
func (c *Config) ArticleDirs(workspace string) []string {
	return []string{c.DraftsDir(workspace), c.PostsDir(workspace), c.ClosedDir(workspace)}
}
func (c *Config) WaitTimeout() int {
	if c.Publish.WaitTimeout <= 0 {
		return 180
	}
	return c.Publish.WaitTimeout
}
