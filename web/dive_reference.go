package web

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/session"
)

// Only a direct user goal may cross a desktop grant boundary. Never keep
// an old frame, coordinates, control handles, model reply or ticket here.
type diveReference struct {
	run, display, device, route, vision, goal string
	click                                     bool
	until                                     time.Time
	presence                                  *diveConversation
}

// Called under Session.mu. An unreferenced question can always use its
// ordinary scope. A reference cannot upgrade an observation to input.
func (s *Session) diveReferenceLocked(run, display, device, route, vision string, click, snapshot bool) (string, bool) {
	if run == "" {
		return "", !click
	}
	r := s.diveReference
	if r == nil || r.run != run || display == "" || r.display != display || r.device != device || r.route != route ||
		r.vision != vision || click == snapshot || (click && !r.click) {
		return "", false
	}
	if d := r.presence; d != nil {
		d.registry.mu.Lock()
		defer d.registry.mu.Unlock()
		if d.registry.active[d.key] != d || d.session != s.ID || d.id != display || !time.Now().Before(d.expires) {
			return "", false
		}
		return d.referenceGoal, d.referenceGoal != ""
	}
	if !time.Now().Before(r.until) || r.goal == "" {
		return "", false
	}
	return r.goal, true
}

var (
	diveSingleClick = regexp.MustCompile(`(?i)[点點](?:一[下次]|[开開])|[点點单單][击擊](?:一[下次])?|\bclick\b`)
	diveUnsafeClick = regexp.MustCompile(`(?i)不要|不许|不用|请勿|禁止|别点|别再|取消|无法|如果|假如|“|”|「|」|双击|右击|右键|长按|拖动|连续|删除|清空|卸载|关闭|同意|确认支付|购买|转账|支付|付款|发送|提交|保存|授权|登录|密码|执行|运行|下载|上传|安装|\b(do not|never|don't|double|right.click|delete|remove|pay|install|send|submit|approve|buy|save|run|upload)\b`)
)

// A rejected proposal can still leave a useful goal. An unconfirmed input
// cannot. A receipt proves delivery, not that we reached the desired view.
func (t *computerTask) completedReference(run, goal string, timing *session.DiveTiming) *diveReference {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.diveID == "" || t.run != run || !t.vision.fullDesktop || !t.visual || t.reason != "" ||
		timing == nil || timing.RunID != run || timing.Legacy || timing.Partial || timing.Outcome == "uncertain" || len(t.driver.edits) != 0 ||
		t.live.editCount != 0 || strings.TrimSpace(goal) == "" || utf8.RuneCountInString(goal) > 512 {
		return nil
	}
	observed, acted := false, false
	for _, step := range timing.Steps {
		switch step.Kind {
		case "pause":
			if !t.oneClick() || t.live.hold != nil {
				return nil
			}
		case "act":
			if t.oneClick() && t.live.lastAction == "not_executed" && timing.Outcome == "failed" {
				continue // Explicit non-delivery leaves the pre-action observation valid.
			}
			if step.Status == "failed" {
				return nil
			}
			acted, observed = true, false
		case "observe":
			observed = step.Status != "failed"
		}
	}
	if !observed || acted && t.live.lastAction != "verified" {
		return nil
	}
	if t.referenceGoal != "" {
		goal = t.referenceGoal
	}
	canClick := t.oneClick() && (timing.Outcome == "needs_target" || timing.Outcome == "failed") &&
		t.control && !t.snapshotOnly && len(diveSingleClick.FindAllStringIndex(goal, 2)) == 1 && !diveUnsafeClick.MatchString(goal)
	// Bound displays erase the reference on exit, expiry or replacement.
	// Never use the transcript of another Dive to reconstruct it.
	if d := t.display; d != nil {
		d.registry.mu.Lock()
		defer d.registry.mu.Unlock()
		if d.registry.active[d.key] != d || d.run != run || !time.Now().Before(d.expires) {
			return nil
		}
		d.referenceGoal, goal = goal, ""
	}
	return &diveReference{run: run, display: t.diveID, device: t.device, route: t.route, vision: t.vision.model,
		goal: goal, click: canClick, presence: t.display, until: time.Now().Add(10 * time.Minute)}
}
