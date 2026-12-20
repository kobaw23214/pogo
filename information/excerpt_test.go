package information

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yosukeno/pogo/inputref"
)

func TestListShortcutExcerptsAreOnlyInList(t *testing.T) {
	for _, tc := range []struct{ name, content, want string }{
		{"first nonblank line", "\r\n \t\n  第一行\t  正文\u3000开头  \r\n下一行", "第一行 正文 开头"},
		{"120 runes", strings.Repeat("界", 121) + "\nother", strings.Repeat("界", 120)},
		{"empty", " \t\r\n\u3000\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			shortcut := &Shortcut{ID: "shortcut", Title: "Shortcut", Content: tc.content}
			if strings.TrimSpace(tc.content) == "" {
				shortcut.Parts = []inputref.Part{{Type: "text", Text: "structured content"}}
			}
			v, entry := create(t, s, 0, CreateInput{Kind: "shortcut", Name: "Shortcut", Shortcut: shortcut})
			if entry.Excerpt != "" || v.Entries[0].Excerpt != "" {
				t.Fatal("create response gained an excerpt")
			}
			v, err := s.List()
			if err != nil || v.Entries[0].Excerpt != tc.want || v.Entries[0].Shortcut != nil {
				t.Fatalf("list = %+v, %v; want excerpt %q and no body", v, err, tc.want)
			}
			full, err := s.Get(entry.ID, 1)
			if err != nil || full.Excerpt != "" || full.Shortcut.Content != tc.content {
				t.Fatalf("Get changed: %+v, %v", full, err)
			}
			hits, err := s.Search("Shortcut", 10)
			if err != nil || len(hits) != 1 || hits[0].Entry.Excerpt != "" {
				t.Fatalf("Search changed: %+v, %v", hits, err)
			}
			v, entry, err = s.Update(v.Revision, entry.ID, UpdateInput{Name: str("Renamed")})
			if err != nil || entry.Excerpt != "" || v.Entries[0].Excerpt != "" {
				t.Fatalf("update response gained an excerpt: %+v, %v", v, err)
			}
			for _, file := range []string{"index.json", entryPath(entry.ID, 1), entryPath(entry.ID, 2)} {
				data, err := os.ReadFile(filepath.Join(s.Root(), file))
				if err != nil || bytes.Contains(data, []byte(`"excerpt"`)) {
					t.Fatalf("excerpt persisted in %s: %v", file, err)
				}
			}
		})
	}
}

func TestListFileExcerpts(t *testing.T) {
	for _, tc := range []struct{ name, content, want string }{
		{"notes.md", "\n \t\n  # 走查纪要\t  正文  \n下一行", "走查纪要 正文"},
		{"data.csv", "\r\n  a,b \r\n1,2", "a,b"},
		{"long.txt", strings.Repeat("好", 121), strings.Repeat("好", 120)},
		{"mime.custom", "  text by MIME\nnext", "text by MIME"},
		{"extension.ts", "const value = 1;\nnext", "const value = 1;"},
		{"half-rune.txt", strings.Repeat(" ", 4091) + "\n中文", "中"},
		{"beyond-limit.txt", strings.Repeat("\n", 4096) + "not read", ""},
		{"invalid.txt", "valid line\n\xff", ""},
		{"incomplete-eof.txt", "valid line\n\xe4\xb8", ""},
		{"binary.txt", "valid line\n\x00binary", ""},
		{"binary.bin", "\x00\x01\xffbinary", ""},
		{"document.docx", "looks like text but is Office", ""},
		{"spreadsheet.xlsx", "looks like text", ""},
		{"slides.pptx", "looks like text", ""},
		{"image.png", "looks like text", ""},
		{"document.pdf", "%PDF-1.7\nbody", ""},
		{"empty.txt", "\n \t", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			a, err := s.PutAsset(tc.name, "", strings.NewReader(tc.content), MaxAssetBytes)
			if err != nil {
				t.Fatal(err)
			}
			v, entry := create(t, s, 0, CreateInput{Kind: "file", Name: tc.name, File: &a})
			if a.Size != int64(len(tc.content)) || entry.Excerpt != "" || v.Entries[0].Excerpt != "" {
				t.Fatal("upload/create shape changed")
			}
			v, err = s.List()
			if err != nil || v.Entries[0].Excerpt != tc.want || !utf8.ValidString(v.Entries[0].Excerpt) {
				t.Fatalf("list = %+v, %v; want %q", v, err, tc.want)
			}
			data, err := json.Marshal(v.Entries[0])
			if err != nil || bytes.Contains(data, []byte(`"excerpt"`)) != (tc.want != "") {
				t.Fatalf("optional excerpt JSON: %s, %v", data, err)
			}
		})
	}
}

func TestListFileExcerptCacheAcrossNamesAndStoreHandles(t *testing.T) {
	s := testStore(t)
	var revision int64
	var sha string
	for _, name := range []string{"first.txt", "second.md"} {
		a, err := s.PutAsset(name, "", strings.NewReader("cached first line\nsecond"), MaxAssetBytes)
		if err != nil {
			t.Fatal(err)
		}
		sha = a.SHA256
		v, _ := create(t, s, revision, CreateInput{Kind: "file", Name: name, File: &a})
		revision = v.Revision
	}
	v, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.Root(), "assets", sha, "data")); err != nil {
		t.Fatal(err)
	}
	// Reopening is what the HTTP layer does on every request. With the bytes
	// removed, these excerpts can only come from the content's shared cache.
	reopened, err := Open(s.Root(), s.ScopeID())
	if err != nil {
		t.Fatal(err)
	}
	again, err := reopened.List()
	if err != nil || len(again.Entries) != 2 {
		t.Fatalf("cached list = %+v, %v", again, err)
	}
	for i, entry := range again.Entries {
		if entry.Excerpt != "cached first line" || entry.Excerpt != v.Entries[i].Excerpt {
			t.Fatalf("content was reread: %+v", entry)
		}
	}
}

func TestListMissingFilesFoldersAndEmptyExcerptCache(t *testing.T) {
	s := testStore(t)
	v, _ := create(t, s, 0, CreateInput{Kind: "folder", Name: "folder"})
	a, err := s.PutAsset("missing.txt", "", strings.NewReader("unreadable content"), MaxAssetBytes)
	if err != nil {
		t.Fatal(err)
	}
	v, _ = create(t, s, v.Revision, CreateInput{Kind: "file", Name: a.Name, File: &a})
	dataPath := filepath.Join(s.Root(), "assets", a.SHA256, "data")
	if err := os.Remove(dataPath); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		v, err = s.List()
		if err != nil || len(v.Entries) != 2 || v.Entries[0].Excerpt != "" || v.Entries[1].Excerpt != "" {
			t.Fatalf("list should omit excerpts: %+v, %v", v, err)
		}
		if attempt == 0 {
			if err := os.WriteFile(dataPath, []byte("unreadable content"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
