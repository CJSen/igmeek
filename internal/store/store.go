// Package store owns the .igmeek state: which issue maps to which file, and
// which image hash already has a URL. Filenames are display only; the issue
// number is the key.
package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Entry struct {
	Issue     int      `json:"issue"`
	File      string   `json:"file"`
	Title     string   `json:"title"`
	Labels    []string `json:"labels,omitempty"`
	State     string   `json:"state,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
	URL       string   `json:"url,omitempty"`
}

type Index struct {
	Posts []Entry `json:"posts"`

	// Recovered is set when index.json could not be parsed: the broken file is
	// moved aside and the index continues empty instead of blocking every
	// command that needs it.
	Recovered string `json:"-"`

	path string
	mu   sync.Mutex
}

func LoadIndex(stateDir string) (*Index, error) {
	idx := &Index{path: filepath.Join(stateDir, "index.json")}
	data, err := os.ReadFile(idx.path)
	if err != nil {
		if os.IsNotExist(err) {
			return idx, nil
		}
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return idx, nil
	}
	// index.json is written as a bare array; tolerate {"posts": [...]} too so
	// either shape loads. A shape mismatch used to abort publish with
	// "cannot unmarshal array into Go value of type store.Index".
	if trimmed[0] == '[' {
		var posts []Entry
		if err := json.Unmarshal(trimmed, &posts); err == nil {
			idx.Posts = posts
			idx.normalize()
			return idx, nil
		}
	} else if err := json.Unmarshal(trimmed, idx); err == nil {
		idx.normalize()
		return idx, nil
	}
	idx.Posts = nil
	idx.Recovered = idx.quarantine(data)
	return idx, nil
}

// normalize drops entries that carry no issue number, which can only be junk.
func (i *Index) normalize() {
	kept := i.Posts[:0]
	for _, e := range i.Posts {
		if e.Issue > 0 {
			kept = append(kept, e)
		}
	}
	i.Posts = kept
}

// quarantine moves an unreadable index aside and returns its new path.
func (i *Index) quarantine(data []byte) string {
	backup := i.path + ".corrupt-" + time.Now().Format("20060102-150405")
	if err := os.WriteFile(backup, data, 0o644); err != nil {
		return ""
	}
	_ = os.Remove(i.path)
	return backup
}

func (i *Index) Save() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	sort.Slice(i.Posts, func(a, b int) bool { return i.Posts[a].Issue < i.Posts[b].Issue })
	if err := writeJSON(i.path, i.Posts); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", i.path, err)
	}
	return nil
}

func (i *Index) FindByIssue(issue int) (Entry, bool) {
	for _, e := range i.Posts {
		if e.Issue == issue {
			return e, true
		}
	}
	return Entry{}, false
}

func (i *Index) FindByFile(rel string) (Entry, bool) {
	for _, e := range i.Posts {
		if e.File == rel {
			return e, true
		}
	}
	return Entry{}, false
}

// Upsert keys on the issue number and re-points the file when the user renamed
// it, which is the whole reason the index exists.
func (i *Index) Upsert(e Entry) {
	e.UpdatedAt = time.Now().Format(time.RFC3339)
	for n := range i.Posts {
		if i.Posts[n].Issue == e.Issue {
			i.Posts[n] = e
			return
		}
	}
	i.Posts = append(i.Posts, e)
}

type ImageRecord struct {
	URL        string `json:"url"`
	Size       int64  `json:"size"`
	Repo       string `json:"repo"`
	UploadedAt string `json:"uploaded_at"`
}

// Images caches sha256 → asset URL, partitioned by repo. The URL is a server
// generated uuid, so content hash is the only possible key.
type Images struct {
	Repos map[string]map[string]ImageRecord `json:"repos"`
	// Paths records the sha last uploaded for a given markdown path, so a
	// changed image can be reported ("内容已变，重新上传") instead of silently
	// burning another upload with no explanation.
	Paths map[string]map[string]string `json:"paths,omitempty"`
	Daily map[string]int               `json:"daily_uploads"`

	path string
	mu   sync.Mutex
}

func LoadImages(stateDir string) (*Images, error) {
	im := &Images{Repos: map[string]map[string]ImageRecord{}, Daily: map[string]int{}}
	im.path = filepath.Join(stateDir, "images.json")
	data, err := os.ReadFile(im.path)
	if err != nil {
		if os.IsNotExist(err) {
			return im, nil
		}
		return nil, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, im); err != nil {
			return nil, err
		}
	}
	if im.Repos == nil {
		im.Repos = map[string]map[string]ImageRecord{}
	}
	if im.Paths == nil {
		im.Paths = map[string]map[string]string{}
	}
	if im.Daily == nil {
		im.Daily = map[string]int{}
	}
	im.path = filepath.Join(stateDir, "images.json")
	return im, nil
}

func (im *Images) Get(repo, sha string) (ImageRecord, bool) {
	im.mu.Lock()
	defer im.mu.Unlock()
	recs, ok := im.Repos[repo]
	if !ok {
		return ImageRecord{}, false
	}
	r, ok := recs[sha]
	return r, ok
}

func (im *Images) Put(repo, sha string, rec ImageRecord) {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.Repos[repo] == nil {
		im.Repos[repo] = map[string]ImageRecord{}
	}
	im.Repos[repo][sha] = rec
	im.Daily[time.Now().Format("2006-01-02")]++
}

// PathSha reports which sha a markdown path last uploaded. A hit with a
// different sha than the file on disk means the image itself changed.
func (im *Images) PathSha(repo, key string) (string, bool) {
	im.mu.Lock()
	defer im.mu.Unlock()
	recs, ok := im.Paths[repo]
	if !ok {
		return "", false
	}
	sha, ok := recs[key]
	return sha, ok
}

func (im *Images) PutPath(repo, key, sha string) {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.Paths == nil {
		im.Paths = map[string]map[string]string{}
	}
	if im.Paths[repo] == nil {
		im.Paths[repo] = map[string]string{}
	}
	im.Paths[repo][key] = sha
}

func (im *Images) TodayCount() int {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.Daily[time.Now().Format("2006-01-02")]
}

func (im *Images) Save() error {
	// A zero-value Images (tests, dry runs) has nothing to write to.
	if im.path == "" {
		return nil
	}
	im.mu.Lock()
	defer im.mu.Unlock()
	// Keep only the recent daily counters; older ones have no meaning.
	cutoff := time.Now().AddDate(0, 0, -7).Format("2006-01-02")
	for day := range im.Daily {
		if day < cutoff {
			delete(im.Daily, day)
		}
	}
	return writeJSON(im.path, im)
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
