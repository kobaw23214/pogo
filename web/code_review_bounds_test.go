package web

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// A reviewer reads beneath directory handles wherever the conversation's own
// file tools do: by path, a directory another conversation of the account
// swapped for a link between the look and the open led the read wherever the
// link pointed, another account's workspace included.
func TestReviewersReadBeneathHandlesWhereTheConversationDoes(t *testing.T) {
	if !tools.FileHandlesEnabled() {
		t.Skip("file handles are off in this environment")
	}
	dir := t.TempDir()
	s := &Session{root: dir, cwd: dir, shellScope: &tools.CommandScope{Cwd: dir}}
	if read, ok := s.reviewTools(dir).Get("read"); !ok || !tools.FileHandles(read) {
		t.Error("with a command boundary, the reviewer's read opens by path")
	}
	s.shellScope = nil
	if read, ok := s.reviewTools(dir).Get("read"); !ok || tools.FileHandles(read) {
		t.Error("without one, the reviewer differs from the conversation's own tools")
	}
}

// lateReviewer answers a review only when released, whatever happened to the
// conversation meanwhile; entered says the review is waiting on it.
type lateReviewer struct {
	*codeReviewClient
	entered chan struct{}
	release chan struct{}
}

func (c *lateReviewer) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, d func(llm.Delta)) (llm.Response, error) {
	if strings.HasPrefix(system, "You are a code reviewer the user called on.") {
		select {
		case c.entered <- struct{}{}:
		default:
		}
		<-c.release
		return spending(textTurn(codeReviewAnswer), 700, 50), nil
	}
	return c.codeReviewClient.Stream(ctx, system, history, schemas, d)
}

// A review that ends after its conversation was deleted leaves nothing
// behind: the file beside the transcript went with the conversation, and the
// review does not write it again.
func TestAReviewEndingAfterItsConversationWentWritesNothing(t *testing.T) {
	client := &lateReviewer{codeReviewClient: &codeReviewClient{}, entered: make(chan struct{}, 1), release: make(chan struct{})}
	h, agentID := newRoomHarness(t, nil, func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			client.model = cfg.Model
			return client
		}
	})
	sid := h.studioConversationAs(aliceToken, agentID)
	s := h.session(sid)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "写一份笔记 notes/a.md"}), http.StatusAccepted)
	waitChanges(t, s, 1)
	sidecar := codeReviewPath(s.store.Path())
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/code-review", "", http.StatusAccepted)
	// The reviewer is reading when the conversation goes: what it answers
	// comes after the deletion.
	select {
	case <-client.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the review never reached its model")
	}

	resp := h.doAs(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "")
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	close(client.release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		codeReviewMu.Lock()
		_, running := codeReviewJobs[s]
		codeReviewMu.Unlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the review never ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Errorf("the deleted conversation's review is on disk again (%v)", err)
	}
}

// A finding is named within its review: a page still showing an earlier
// review asks about a finding the later one does not have, and the later
// one's findings stay as they were.
func TestAFindingOfAnEarlierReviewIsNoneOfTheNext(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	s := h.session(h.createSession())
	s.hub.restoreCodeReview(&CodeReview{ID: "cr2", State: CodeReviewDone, Findings: []CodeReviewFinding{{ID: "cr2-f1"}}})
	if _, err := s.SetCodeReviewFinding("cr1-f1", "dismissed"); err == nil {
		t.Fatal("a finding of an earlier review changed the later one")
	}
	if got := s.hub.codeReviewNow(); got.Findings[0].State != "" {
		t.Fatalf("the later review's finding: %+v", got.Findings[0])
	}
	if _, err := s.SetCodeReviewFinding("cr2-f1", "dismissed"); err != nil {
		t.Fatal(err)
	}
}
