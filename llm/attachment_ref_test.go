package llm

import (
	"strings"
	"testing"
)

func TestAttachmentNoteUsesLiteralSessionPath(t *testing.T) {
	for _, rel := range []string{"uploads/deploy.sh", ".pogo/uploads/deploy-2.sh"} {
		b := Block{Type: BlockFile, FilePath: rel, FileKind: "text"}
		text := fileFallbackText(b)
		if !strings.Contains(text, rel) || !strings.Contains(text, "当前会话工作目录") || !strings.Contains(text, "勿拼成绝对路径") || strings.Contains(text, "attachment_id") {
			t.Fatal(text)
		}
		b.AttachmentID = "att_00112233445566778899aabbccddeeff"
		text = fileFallbackText(b)
		if !strings.Contains(text, `attachment_id="`+b.AttachmentID+`"`) || !strings.Contains(text, rel) {
			t.Fatal(text)
		}
	}
}

func TestZIPAttachmentNoteUsesVirtualPaths(t *testing.T) {
	for _, b := range []Block{
		{Type: BlockFile, FilePath: "uploads/old.zip"},
		{Type: BlockFile, FilePath: ".pogo/uploads/交接/样本-2.ZIP", FileKind: "binary", FileSize: 2048, AttachmentID: "att_00112233445566778899aabbccddeeff"},
	} {
		wire := toWireMessages("", []Message{{Role: RoleUser, Content: []Block{b}}})
		if len(wire) != 1 {
			t.Fatalf("unexpected wire messages: %+v", wire)
		}
		text := wire[0].Content
		for _, want := range []string{b.FilePath, "当前会话工作目录", "勿拼成绝对路径", "未自动解压", "ls", "read", "每层 .zip"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %q in %s", want, text)
			}
		}
		if strings.Contains(text, "不要直接 read") || strings.Contains(text, "read(attachment_id") || strings.Contains(text, "attachment_id") != (b.AttachmentID != "") || !strings.Contains(text, b.AttachmentID) {
			t.Fatal(text)
		}
	}
	b := Block{Type: BlockFile, FilePath: ".pogo/uploads/folder.zip/file.bin", FileKind: "binary"}
	if text := fileFallbackText(b); !strings.Contains(text, "不要直接 read") || strings.Contains(text, "未自动解压") {
		t.Fatal(text)
	}
}
