package session

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

const orderedTitleElement = "<page-element source=\"中文页面\" url=\"https://fixture.invalid/\">\nobservation_ref: p7\nelement: button &quot;导出全部&quot;\nposition: 10% top 20% left 100×40\n</page-element>"

func TestOrderedUserInputTitleKeepsAuthoredOrderWithoutObservationMarkup(t *testing.T) {
	m := llm.Message{Role: llm.RoleUser, InputLayout: "inline", Content: []llm.Block{
		{Type: llm.BlockText, Text: "点击"}, {Type: llm.BlockText, Text: orderedTitleElement, InputElement: true},
		{Type: llm.BlockText, Text: "再处理"}, {Type: llm.BlockFile, FilePath: "uploads/folder/规则.xlsx", FileName: "规则.xlsx"},
		{Type: llm.BlockText, Text: "对照"}, {Type: llm.BlockImage, ImageRef: "uploads/图.png", ImageName: "图.png"},
	}}
	original := m.Text()
	if got, want := UserInputTitle(m), "点击〔button \"导出全部\"〕再处理〔规则.xlsx〕对照〔图.png〕"; got != want {
		t.Fatalf("title=%q want=%q", got, want)
	}
	if m.Text() != original || !strings.Contains(m.Text(), "<page-element") {
		t.Fatal("title derivation changed model/history body")
	}
	m.InputLayout = ""
	if got := UserInputTitle(m); got != original {
		t.Fatalf("old message title changed: %q", got)
	}
}

func TestOrderedUserInputTitleNamesElementAndAttachmentOnlyMessages(t *testing.T) {
	for _, tc := range []struct {
		name   string
		blocks []llm.Block
		want   string
	}{
		{"element", []llm.Block{{Type: llm.BlockText, Text: orderedTitleElement, InputElement: true}}, "〔button \"导出全部\"〕"},
		{"element_without_label", []llm.Block{{Type: llm.BlockText, Text: "<page-element source=\"x\" url=\"https://fixture.invalid\">\nobservation_ref: p1\n</page-element>", InputElement: true}}, "〔页面元素〕"},
		{"file", []llm.Block{{Type: llm.BlockFile, FilePath: "uploads/folder/data.csv"}}, "〔data.csv〕"},
		{"image", []llm.Block{{Type: llm.BlockImage, ImageRef: "uploads/folder/图.png"}}, "〔图.png〕"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := llm.Message{Role: llm.RoleUser, InputLayout: "inline", Content: tc.blocks}
			if got := UserInputTitle(m); got != tc.want {
				t.Fatalf("title=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestOrderedUserInputTitleMatchesDiskAndPreservesCustomTitle(t *testing.T) {
	dir := t.TempDir()
	store, err := Create(dir, "/work", "k3", "ordered-title")
	if err != nil {
		t.Fatal(err)
	}
	m := llm.Message{Role: llm.RoleUser, InputLayout: "inline", Content: []llm.Block{{Type: llm.BlockText, Text: "点击"}, {Type: llm.BlockText, Text: orderedTitleElement, InputElement: true}, {Type: llm.BlockText, Text: "再继续"}}}
	if err := store.Append(m); err != nil {
		t.Fatal(err)
	}
	infos, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Title != Title(UserInputTitle(m)) || strings.Contains(infos[0].Title, "page-element") {
		t.Fatalf("disk title leaked observation: %+v", infos)
	}
	custom := "我自己的会话标题"
	if err := store.AppendMeta(&Meta{Title: &custom}); err != nil {
		t.Fatal(err)
	}
	infos, err = List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if infos[0].Title != custom {
		t.Fatalf("custom title overwritten: %q", infos[0].Title)
	}
}

// Walkthrough 10: files sent ahead of the words named the sidebar row, and a
// row shows only its first few characters.
func TestOrderedUserInputTitleSaysTheWordsBeforeTheFilesSentAheadOfThem(t *testing.T) {
	file := func(name string) llm.Block {
		return llm.Block{Type: llm.BlockFile, FilePath: "uploads/" + name, FileName: name}
	}
	for _, tc := range []struct {
		name   string
		layout string
		blocks []llm.Block
		want   string
	}{
		{"files above the text", "top", []llm.Block{file("report.pdf"), file("data.csv"), {Type: llm.BlockText, Text: "慢慢写一份季度报告\n"}}, "慢慢写一份季度报告〔report.pdf〕〔data.csv〕"},
		{"an image above the text", "top", []llm.Block{{Type: llm.BlockImage, ImageRef: "uploads/图.png", ImageName: "图.png"}, {Type: llm.BlockText, Text: "这张图里是什么"}}, "这张图里是什么〔图.png〕"},
		// Inline, the file is a word of the sentence: "a 和 b 比一比" stays as written.
		{"a file put first in an inline sentence", "inline", []llm.Block{file("a.pdf"), {Type: llm.BlockText, Text: "和"}, file("b.pdf"), {Type: llm.BlockText, Text: "比一比"}}, "〔a.pdf〕和〔b.pdf〕比一比"},
		{"files only", "top", []llm.Block{file("report.pdf"), {Type: llm.BlockText, Text: "  "}, file("data.csv")}, "〔report.pdf〕〔data.csv〕"},
		{"a shortcut is words", "top", []llm.Block{{Type: llm.BlockText, Text: "周报", InputShortcut: &llm.InputShortcutSnapshot{Title: "周报"}}, file("data.csv"), {Type: llm.BlockText, Text: "本周的"}}, "〔周报〕〔data.csv〕本周的"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := llm.Message{Role: llm.RoleUser, InputLayout: tc.layout, Content: tc.blocks}
			if got := UserInputTitle(m); got != tc.want {
				t.Fatalf("title=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestFirstLayerNameFromUploadRoots(t *testing.T) {
	for _, p := range []string{"uploads/reports/month/data.csv", ".pogo/uploads/reports/month/data.csv", `.pogo\uploads\reports\month\data.csv`} {
		if got := firstLayerName(p, "data.csv"); got != "reports" {
			t.Errorf("firstLayerName(%q) = %q", p, got)
		}
	}
}
