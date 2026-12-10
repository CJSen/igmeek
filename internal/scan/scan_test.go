package scan

import (
	"strings"
	"testing"
)

func TestScanAllForms(t *testing.T) {
	body := `![说明](./images/a.png)
![带title](images/b.png "标题")
<img src="./images/c.png" width="400">
![参考式][img1]

[img1]: ./images/d.png

![网络图](https://example.com/x.png)
`
	refs := Scan(body)
	var paths []string
	for _, r := range refs {
		paths = append(paths, r.Path)
	}
	want := []string{"./images/a.png", "images/b.png", "./images/c.png", "./images/d.png", "https://example.com/x.png"}
	if len(paths) != len(want) {
		t.Fatalf("refs = %v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("refs = %v", paths)
		}
	}
	if !IsRemote(paths[4]) || IsRemote(paths[0]) {
		t.Fatal("remote detection wrong")
	}
}

func TestScanSkipsCode(t *testing.T) {
	body := "```\n![x](./images/a.png)\n```\n\n行内 `![y](./images/b.png)` 不算\n\n![z](./images/c.png)\n"
	refs := Scan(body)
	if len(refs) != 1 {
		t.Fatalf("expected 1 ref, got %v", refs)
	}
	if refs[0].Path != "./images/c.png" {
		t.Fatalf("wrong ref: %s", refs[0].Path)
	}
}

func TestRewriteKeepsAltAndTitle(t *testing.T) {
	body := `![说明](./a.png "标题") 和 <img src="./b.png" width="400">`
	refs := Scan(body)
	out := Rewrite(body, refs, func(p string) (string, bool) {
		switch p {
		case "./a.png":
			return "https://github.com/user-attachments/assets/1", true
		case "./b.png":
			return "https://github.com/user-attachments/assets/2", true
		}
		return "", false
	})
	if !strings.Contains(out, `![说明](https://github.com/user-attachments/assets/1 "标题")`) {
		t.Fatalf("inline lost alt/title: %s", out)
	}
	if !strings.Contains(out, `<img src="https://github.com/user-attachments/assets/2" width="400">`) {
		t.Fatalf("html rewrite wrong: %s", out)
	}
	for _, r := range Scan(out) {
		if !IsRemote(r.Path) {
			t.Fatalf("residual local ref: %v", r)
		}
	}
}

func TestRewriteReferenceDefinition(t *testing.T) {
	body := "![图][a]\n\n[a]: ./x.png\n"
	refs := Scan(body)
	out := Rewrite(body, refs, func(string) (string, bool) {
		return "https://example.com/x.png", true
	})
	if !strings.Contains(out, "[a]: https://example.com/x.png") {
		t.Fatalf("definition not rewritten: %s", out)
	}
	if !strings.Contains(out, "![图][a]") {
		t.Fatalf("usage changed: %s", out)
	}
}

func TestIsRemote(t *testing.T) {
	cases := map[string]bool{
		"https://a/b.png":         true,
		"http://a/b.png":          true,
		"//cdn.example.com/a.png": true,
		"data:image/png;base64,x": true,
		"#anchor":                 true,
		"./a.png":                 false,
		"images/a.png":            false,
		"/Users/x/a.png":          false,
		"file:///Users/x/a.png":   false,
	}
	for in, want := range cases {
		if got := IsRemote(in); got != want {
			t.Errorf("IsRemote(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestMaskCodePreservesLength(t *testing.T) {
	body := "a `b` c\n```\nd\n```\ne"
	if got := MaskCode(body); len(got) != len(body) {
		t.Fatalf("length changed: %d vs %d", len(got), len(body))
	}
}
