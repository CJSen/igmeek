// Package auth resolves the GitHub token and stores it out of the workspace.
// A token is never written to igmeek.toml: that file gets committed and pasted
// into issues.
package auth

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	keychainService = "igmeek"
	keychainAccount = "token"
)

type Source string

const (
	FromEnv      Source = "IGMEEK_TOKEN 环境变量"
	FromKeychain Source = "系统钥匙串"
	FromFile     Source = "~/.config/igmeek/token"
	FromGH       Source = "gh 的登录态（只读复用）"
	FromNone     Source = ""
)

type Credential struct {
	Token  string
	Source Source
}

func configHome() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".config")
}

func configDir() string { return filepath.Join(configHome(), "igmeek") }

func tokenPath() string    { return filepath.Join(configDir(), "token") }
func loginPath() string    { return filepath.Join(configDir(), "login.json") }

// Resolve walks the documented order: env, keychain, private file, gh hosts.
func Resolve() (Credential, error) {
	if v := strings.TrimSpace(os.Getenv("IGMEEK_TOKEN")); v != "" {
		return Credential{Token: v, Source: FromEnv}, nil
	}
	if v := keychainGet(); strings.TrimSpace(v) != "" {
		return Credential{Token: strings.TrimSpace(v), Source: FromKeychain}, nil
	}
	if data, err := os.ReadFile(tokenPath()); err == nil {
		if v := strings.TrimSpace(string(data)); v != "" {
			return Credential{Token: v, Source: FromFile}, nil
		}
	}
	if v := fromGHHosts(); v != "" {
		return Credential{Token: v, Source: FromGH}, nil
	}
	return Credential{}, errors.New("未找到 GitHub token：运行 igmeek login 粘贴一个，或设置 IGMEEK_TOKEN")
}

// Store prefers the keychain and falls back to a 0600 file.
func Store(token string) (string, error) {
	if err := keychainSet(token); err == nil {
		// Make sure the plaintext copy does not linger after a keychain write.
		_ = os.Remove(tokenPath())
		recordLogin()
		return "系统钥匙串", nil
	}
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(tokenPath(), []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(tokenPath(), 0o600); err != nil {
		return "", err
	}
	recordLogin()
	return tokenPath(), nil
}

func Delete() error {
	var errs []error
	if err := keychainDelete(); err != nil {
		errs = append(errs, err)
	}
	if err := os.Remove(tokenPath()); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	if err := os.Remove(loginPath()); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func recordLogin() {
	payload := map[string]string{"at": time.Now().Format(time.RFC3339)}
	data, _ := json.Marshal(payload)
	_ = os.MkdirAll(configDir(), 0o700)
	_ = os.WriteFile(loginPath(), data, 0o600)
}

// LoginAt reports when the token was pasted, so status can say how old it is.
// The API never returns a fine-grained token's expiry.
func LoginAt() (time.Time, bool) {
	data, err := os.ReadFile(loginPath())
	if err != nil {
		return time.Time{}, false
	}
	var payload struct {
		At string `json:"at"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, payload.At)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func keychainGet() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.Command("security", "find-generic-password",
		"-s", keychainService, "-a", keychainAccount, "-w").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func keychainSet(token string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("no keychain")
	}
	cmd := exec.Command("security", "add-generic-password", "-U",
		"-s", keychainService, "-a", keychainAccount, "-w", token)
	cmd.Stderr = nil
	return cmd.Run()
}

func keychainDelete() error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	cmd := exec.Command("security", "delete-generic-password",
		"-s", keychainService, "-a", keychainAccount)
	return cmd.Run()
}

// keychainGetGeneric reads any generic password entry.
func keychainGetGeneric(service, account string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.Command("security", "find-generic-password",
		"-s", service, "-a", account, "-w").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// fromGHHosts reads gh's own credential without ever writing to it. Newer gh
// builds keep the token in the macOS keychain instead of hosts.yml, so that is
// the second place checked.
func fromGHHosts() string {
	data, err := os.ReadFile(filepath.Join(configHome(), "gh", "hosts.yml"))
	if err != nil {
		return ""
	}
	var inGithub bool
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "github.com:") || strings.HasPrefix(line, "  github.com:") {
			inGithub = true
			continue
		}
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			inGithub = false
		}
		if !inGithub {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "oauth_token:") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "oauth_token:"))
		}
		if strings.HasPrefix(trimmed, "user:") {
			if user := strings.TrimSpace(strings.TrimPrefix(trimmed, "user:")); user != "" {
				if tok := keychainGetGeneric("gh:github.com", user); strings.TrimSpace(tok) != "" {
					return strings.TrimSpace(tok)
				}
			}
		}
	}
	return ""
}

// SourceNote describes where the current token came from, for init/doctor.
func SourceNote(src Source) string {
	switch src {
	case FromGH:
		return "已复用 gh 的登录态（只读，不会修改它）"
	case FromEnv:
		return "使用 IGMEEK_TOKEN 环境变量"
	default:
		return ""
	}
}
