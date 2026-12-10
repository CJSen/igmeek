// Package store owns the .igmeek state: which issue maps to which file, and
// which image hash already has a URL. Filenames are display only; the issue
// number is the key.
package store

import (
	"encoding/json"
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
	if len(data) == 0 {
		return idx, nil
	}
	if err := json.Unmarshal(data, idx); err != nil {
		return nil, err
	}
	idx.path = filepath.Join(stateDir, "index.json")
	return idx, nil
}

func (i *Index) Save() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	sort.Slice(i.Posts, func(a, b int) bool { return i.Posts[a].Issue < i.Posts[b].Issue })
	return writeJSON(i.path, i.Posts)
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
	Daily map[string]int                    `json:"daily_uploads"`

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

func (im *Images) TodayCount() int {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.Daily[time.Now().Format("2006-01-02")]
}

func (im *Images) Save() error {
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
