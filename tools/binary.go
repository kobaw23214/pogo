package tools

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// sniffLen is how much of a file read looks at before deciding it is text. It
// is the window git uses for the same question, and far more than any format's
// magic number needs.
const sniffLen = 8000

// readText returns the bytes of a file read is willing to show.
//
// read used to hand back whatever was on disk, cut to its line and byte limits:
// pointed at an image or a spreadsheet it put up to 50 KB of mojibake into the
// conversation, which costs the context and teaches the model nothing. The head
// is looked at first, and a file that is not text is refused before the rest of
// it is read — a disk image is never pulled into memory to be turned away.
//
// The judgement is by content, not by name. An extension is a claim; a .txt full
// of NUL bytes is not text and a file called Makefile is.
func readText(path, shown string) ([]byte, error) {
	return readTextWith(pathOps{}, path, shown)
}

// readTextWith is readText through an execution's fileOps.
func readTextWith(ops fileOps, path, shown string) ([]byte, error) {
	f, err := ops.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, sniffLen)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	head = head[:n]
	if refusal := notText(shown, head); refusal != nil {
		return nil, refusal
	}
	if n < sniffLen {
		return head, nil
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return append(head, rest...), nil
}

// notText says why read will not show a file, or returns nil when its head
// reads as text.
//
// Two signs, either sufficient. A NUL byte: text does not contain one, and
// nearly every binary format has one within its first few kilobytes — the test
// git and grep use. Or a head that mostly fails to decode as UTF-8: a format
// that happens to have no NUL up front, or text in another encoding, which is
// just as unreadable once its bytes have been replaced on the way to the model.
// "Mostly" is more than a tenth of the bytes and at least eight of them, so a
// source file with one stray Latin-1 character in a comment still reads.
//
// Signatures alone decide nothing, with one exception (PDF, below). They are
// too short to trust on their own: a note that begins "BM sales were up" has
// the signature of a bitmap. They are consulted only once the bytes have
// already said the file is not text, to name what it is.
//
// Every refusal says what to use instead, because the alternative is a model
// that tries read again with an offset.
func notText(path string, head []byte) error {
	if len(head) == 0 {
		return nil
	}
	// UTF-16 and UTF-32 text is full of NUL bytes and is still text; it gets the
	// advice for an encoding, not the advice for a binary.
	if name := wideEncoding(head); name != "" {
		return fmt.Errorf("%s is %s text, and read expects UTF-8, so it would come out as garbage. "+
			"Convert it with a shell command, for example: iconv -f %s -t UTF-8 %s > converted.txt — then read the converted file",
			path, name, name, path)
	}
	hasNUL := bytes.IndexByte(head, 0) >= 0
	undecodable := undecodableBytes(head)
	// A PDF is refused on its signature alone. Its objects are plain ASCII and
	// only its streams are compressed, so the head of one can pass for text —
	// and what read would return is page-description syntax, not the document.
	isPDF := bytes.HasPrefix(head, []byte("%PDF-"))
	if !isPDF && !hasNUL && (undecodable < 8 || undecodable*10 <= len(head)) {
		return nil
	}
	what, next := binaryKind(path, head)
	if what == "" {
		if !hasNUL {
			return fmt.Errorf("%s is not UTF-8 text: %d%% of its first %d bytes do not decode. It is either text in "+
				"another encoding (GBK, Shift-JIS, Latin-1) or binary data. With a shell command, \"file -i %s\" names the "+
				"encoding, and \"iconv -f <encoding> -t UTF-8 %s > converted.txt\" converts it — then read the converted file",
				path, undecodable*100/len(head), len(head), path, path)
		}
		what = "binary data"
		next = fmt.Sprintf("With a shell command, \"file %s\" identifies the format, \"xxd %s | head\" shows its first bytes "+
			"and \"strings %s\" lists the text embedded in it", path, path, path)
	}
	return fmt.Errorf("%s is %s, not text, so read cannot show its contents. %s", path, what, next)
}

// wideEncoding names the UTF-16 or UTF-32 flavour a byte-order mark declares.
// The four-byte marks are tested first: UTF-32LE begins with UTF-16LE's.
func wideEncoding(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xFE, 0x00, 0x00}), bytes.HasPrefix(head, []byte{0x00, 0x00, 0xFE, 0xFF}):
		return "UTF-32"
	case bytes.HasPrefix(head, []byte{0xFF, 0xFE}), bytes.HasPrefix(head, []byte{0xFE, 0xFF}):
		return "UTF-16"
	}
	return ""
}

// undecodableBytes counts the bytes of head that are not part of a valid UTF-8
// sequence. A sequence cut off by the end of the sample is not counted: the
// sample ends where it ends, and the rest of that character is in the file.
func undecodableBytes(head []byte) int {
	n := 0
	for len(head) > 0 {
		r, size := utf8.DecodeRune(head)
		if r == utf8.RuneError && size == 1 {
			if !utf8.FullRune(head) {
				break
			}
			n++
		}
		head = head[size:]
	}
	return n
}

// binaryKind recognises the formats worth a specific answer and says what to
// use for each. The extension is consulted only to tell apart containers that
// share a signature: every modern Office file is a zip.
func binaryKind(path string, head []byte) (what, next string) {
	ext := strings.ToLower(filepath.Ext(path))
	sniffed := http.DetectContentType(head)
	shell := func(format string, args ...any) string {
		return "With a shell command, " + fmt.Sprintf(format, args...)
	}
	const docs = "Use the docs skill if you have it (read its SKILL.md first): it extracts the text of PDF, Word, Excel and " +
		"PowerPoint files. Without it, use a shell command such as "
	switch {
	case strings.HasPrefix(sniffed, "image/"), bytes.HasPrefix(head, []byte("II*\x00")), bytes.HasPrefix(head, []byte("MM\x00*")):
		format := strings.TrimPrefix(sniffed, "image/")
		if !strings.HasPrefix(sniffed, "image/") {
			format = "tiff"
		}
		return "an image (" + format + ")", fmt.Sprintf("To see what is in it, call the analyze_image tool with this path if you have "+
			"that tool. Without it, a shell command such as \"file %s\" reports only its format and dimensions", path)
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return "a PDF document", docs + fmt.Sprintf("\"pdftotext %s -\"", path)
	case bytes.HasPrefix(head, []byte("PK\x03\x04")) && officeZip(ext, head):
		return "an Office document (" + officeName(ext) + ")", docs + fmt.Sprintf("\"unzip -l %s\" to see its parts", path)
	case bytes.HasPrefix(head, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}):
		return "a legacy Office document (" + officeName(ext) + ")", docs +
			fmt.Sprintf("\"antiword %s\" for a .doc file", path)
	case bytes.HasPrefix(head, []byte("SQLite format 3\x00")):
		return "an SQLite database", shell("\"sqlite3 %s .tables\" lists its tables and \"sqlite3 %s .schema\" their columns; "+
			"query what you need from there", path, path)
	case bytes.HasPrefix(head, []byte("PK\x03\x04")), bytes.HasPrefix(head, []byte("PK\x05\x06")):
		return "a zip archive", shell("\"unzip -l %s\" lists its contents; extract the text files you need and read those", path)
	case bytes.HasPrefix(head, []byte{0x1F, 0x8B}):
		return "gzip-compressed data", shell("\"gzip -dc %s | head\" shows the start of what is inside, and \"tar -tzf %s\" "+
			"lists it if it is a tarball", path, path)
	case len(head) >= 262 && string(head[257:262]) == "ustar":
		return "a tar archive", shell("\"tar -tf %s\" lists its contents; extract the text files you need and read those", path)
	case bytes.HasPrefix(head, []byte("7z\xBC\xAF\x27\x1C")), bytes.HasPrefix(head, []byte("Rar!")),
		bytes.HasPrefix(head, []byte("BZh")), bytes.HasPrefix(head, []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}),
		bytes.HasPrefix(head, []byte{0x28, 0xB5, 0x2F, 0xFD}):
		return "a compressed archive", shell("\"file %s\" names the format; list or extract it with the matching tool, "+
			"then read the text files you need", path)
	case bytes.HasPrefix(head, []byte("\x7FELF")), bytes.HasPrefix(head, []byte("MZ")),
		bytes.HasPrefix(head, []byte{0xCF, 0xFA, 0xED, 0xFE}), bytes.HasPrefix(head, []byte{0xCE, 0xFA, 0xED, 0xFE}),
		bytes.HasPrefix(head, []byte{0xCA, 0xFE, 0xBA, 0xBE}), bytes.HasPrefix(head, []byte("\x00asm")):
		return "a compiled program", shell("\"file %s\" identifies it and \"strings %s | head -50\" lists text embedded in it; "+
			"read its source instead if that is what you are after", path, path)
	case strings.HasPrefix(sniffed, "audio/"), strings.HasPrefix(sniffed, "video/"):
		return "a media file (" + sniffed + ")", shell("\"file %s\" reports its format; its contents are not text", path)
	}
	return "", ""
}

// officeZip tells an Office Open XML file from any other zip. The package's
// first entry is conventionally [Content_Types].xml, which lands in the head;
// the extension settles the files written by tools that order entries otherwise.
func officeZip(ext string, head []byte) bool {
	switch ext {
	case ".docx", ".docm", ".dotx", ".xlsx", ".xlsm", ".xltx", ".pptx", ".pptm", ".ppsx":
		return true
	}
	return bytes.Contains(head, []byte("[Content_Types].xml"))
}

func officeName(ext string) string {
	switch ext {
	case ".docx", ".docm", ".dotx", ".doc", ".dot":
		return "Word"
	case ".xlsx", ".xlsm", ".xltx", ".xls":
		return "Excel"
	case ".pptx", ".pptm", ".ppsx", ".ppt":
		return "PowerPoint"
	}
	return "Word, Excel or PowerPoint"
}
