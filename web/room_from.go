package web

// Starting a group conversation from one of the caller's own conversations.
//
// The private conversation stays private: nothing of it is shared but what
// its owner chooses, which is the words of its latest messages (at most ten,
// as Teams allows when a group chat is started from Copilot) and files they
// pick from its workspace, copied into the room's. The words go into the
// room's log as one "brought from a private conversation" line, which every
// member reads and the Agent meets in its room events on its first run.
// Tool calls, tool results and reasoning stay behind: they are the private
// conversation's working state, often long, and can hold what the owner
// would not think to check before sharing.
//
// The plan, with the defaults taken and their alternatives, is item three of
// docs/group-chat-phase4.md.

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/prefs"
)

const (
	roomKindContext = "context"

	// roomBringMax is how many messages a room can be started with.
	roomBringMax = 10
	// roomBringRunes bounds one brought message.
	roomBringRunes = 2000
	// roomBringFiles bounds the files copied in.
	roomBringFiles = 20
)

// RoomImported is one message brought from a private conversation.
type RoomImported struct {
	// Role is "user" for what the owner asked, "assistant" for the Agent's
	// answer.
	Role string `json:"role"`
	Text string `json:"text"`
}

// roomSource is what a room is started from, checked before the room exists:
// the conversation's words to bring and the files to copy, already read.
type roomSource struct {
	messages []RoomImported
	files    []roomSourceFile
}

type roomSourceFile struct {
	name string
	data []byte
}

// roomSourceFor checks a request to start a room from a conversation: the
// caller's own, with the same Agent, not itself a room, not mid-run, and only
// files inside its workspace that an upload would accept.
func (s *Server) roomSourceFor(r *http.Request, agentID, sid string, bring int, files []string) (roomSource, int, error) {
	var out roomSource
	if bring < 0 || bring > roomBringMax {
		return out, http.StatusBadRequest, fmt.Errorf("最多带 %d 条消息", roomBringMax)
	}
	if len(files) > roomBringFiles {
		return out, http.StatusBadRequest, fmt.Errorf("最多带 %d 个文件", roomBringFiles)
	}
	if !validID(sid) || !s.ownsSession(r, sid) {
		return out, http.StatusNotFound, ErrNotFound
	}
	if _, isRoom := s.roomOf(sid); isRoom {
		return out, http.StatusBadRequest, errors.New("这已经是一个群聊")
	}
	if b, ok := s.mgr.studio.binding(sid); !ok || b.Agent.ID != agentID {
		return out, http.StatusBadRequest, errors.New("只能从同一个 Agent 的对话发起群聊")
	}
	src, err := s.mgr.Get(sid)
	if err != nil {
		return out, http.StatusNotFound, ErrNotFound
	}
	snap := src.Hub().Snapshot()
	if snap.Run.Active {
		return out, http.StatusConflict, errors.New("这段对话的 Agent 还在工作，等它做完再发起群聊")
	}
	out.messages = broughtMessages(snap.Messages, bring)

	p := prefs.Default()
	if loaded, err := prefs.Load(s.prefsPath()); err == nil {
		p = loaded
	}
	maxBytes := int64(effectiveAttachMaxMB(p.AttachmentMaxMB)) << 20
	allowed := effectiveAttachExts(p.AttachmentExts)
	seen := map[string]bool{}
	srcFiles := src.filesAt(src.cwd)
	defer srcFiles.Close()
	for _, rel := range files {
		rel = filepath.ToSlash(filepath.Clean(strings.TrimSpace(rel)))
		if rel == "." || seen[rel] {
			continue
		}
		seen[rel] = true
		abs, err := attachAbs(src.cwd, rel)
		if err != nil {
			return out, http.StatusBadRequest, fmt.Errorf("文件 %q 不在这段对话的工作区里", rel)
		}
		info, err := srcFiles.Lstat(abs)
		if err != nil || !info.Mode().IsRegular() {
			return out, http.StatusBadRequest, fmt.Errorf("文件 %q 不存在", rel)
		}
		if info.Size() > maxBytes {
			return out, http.StatusBadRequest, fmt.Errorf("文件 %q 超过 %d MB 上限", rel, maxBytes>>20)
		}
		data, err := srcFiles.ReadFile(abs)
		if err != nil {
			return out, http.StatusBadRequest, fmt.Errorf("文件 %q 读不出来", rel)
		}
		if _, _, _, err := classifyAttachmentData(filepath.Base(rel), data, allowed, attachTextExts); err != nil {
			return out, http.StatusBadRequest, fmt.Errorf("文件 %q：%v", rel, err)
		}
		out.files = append(out.files, roomSourceFile{name: filepath.Base(rel), data: data})
	}
	return out, 0, nil
}

// broughtMessages is the words of the last n messages that have any: what
// the owner asked and what the Agent answered, nothing of tool use or
// reasoning, each clipped.
func broughtMessages(msgs []Message, n int) []RoomImported {
	var out []RoomImported
	for i := len(msgs) - 1; i >= 0 && len(out) < n; i-- {
		m := msgs[i]
		if m.Role != string(llm.RoleUser) && m.Role != string(llm.RoleAssistant) {
			continue
		}
		var parts []string
		for _, b := range m.Content {
			// Context the host added to a request (room events, loaded
			// skills and the like) is marked and is not the owner's words.
			if b.Type == llm.BlockText && !b.InputRoomEvents && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, strings.TrimSpace(b.Text))
			}
		}
		text := strings.Join(parts, "\n\n")
		if text == "" {
			continue
		}
		if utf8.RuneCountInString(text) > roomBringRunes {
			text = string([]rune(text)[:roomBringRunes]) + "…"
		}
		out = append(out, RoomImported{Role: m.Role, Text: text})
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// bringIntoRoom copies the chosen files into the room's uploads and files the
// brought words and files as one line of the room's log.
func (s *Server) bringIntoRoom(room *Session, me string, src roomSource) error {
	if len(src.messages) == 0 && len(src.files) == 0 {
		return nil
	}
	p := prefs.Default()
	if loaded, err := prefs.Load(s.prefsPath()); err == nil {
		p = loaded
	}
	maxBytes := int64(effectiveAttachMaxMB(p.AttachmentMaxMB)) << 20
	allowed := effectiveAttachExts(p.AttachmentExts)
	var files []RoomFile
	roomFiles := room.filesAt(room.cwd)
	defer roomFiles.Close()
	for _, f := range src.files {
		meta, err := saveAttachment(roomFiles, room.cwd, "", f.name, "", allowed, maxBytes, strings.NewReader(string(f.data)))
		if err != nil {
			return fmt.Errorf("复制文件 %s：%w", f.name, err)
		}
		noteSessionUpload(room.cwd, room.ID, meta.Path)
		room.noteRoomUpload(meta.Path, me)
		files = append(files, RoomFile{Path: meta.Path, Name: meta.Name, Kind: meta.Kind, Size: meta.Size, Own: true})
	}
	_, err := room.appendRoomEntry(RoomLogEntry{Kind: roomKindContext, Author: authorFor(me), Imported: src.messages, Files: files})
	return err
}
