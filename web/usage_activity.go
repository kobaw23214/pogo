package web

// What each account did with its Agents over a period, for an administrator
// (docs/work-report.md, phase five: the platform's weekly numbers). The usage
// page's people, with numbers only: no conversation titles, messages or file
// names leave the server through it, the way /api/assistant/stats keeps them.
// Each count is the one the account's own report makes for itself:
//
//	GET /api/usage/activity?from=2026-11-27&to=2026-12-03   (administrators)
//
// Conversations are those with the account's Agents, without assistant
// windows and background records; runs are its scheduled tasks' and
// watches'; versions are of its own Web services; usage is the usage page's.
// Workflow runs are not counted: they are read workflow by workflow, which
// for every account is more than a page should wait for.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/webunit"
)

// usageActivityRow is one account's numbers for the period.
type usageActivityRow struct {
	// Account is the usage page's id for it: the subject on a server with
	// accounts, "" on one without.
	Account       string  `json:"account"`
	Name          string  `json:"name,omitempty"`
	Conversations int     `json:"conversations"` // active in the period
	Started       int     `json:"started"`       // of them, started in it
	Agents        int     `json:"agents"`        // Agents with one of them
	TaskRuns      int     `json:"task_runs"`     // scheduled tasks' and watches' runs started in it
	TaskFailed    int     `json:"task_failed"`   // of them, failed or cut off
	WebVersions   int     `json:"web_versions"`  // new versions of its Web services
	WebFailed     int     `json:"web_failed"`    // of them, not put into use
	Calls         int64   `json:"calls"`
	Tokens        int64   `json:"tokens"` // input and output
	Cost          float64 `json:"cost"`
	PricedCalls   int64   `json:"priced_calls"`
}

// usageActivityAccount is an account the numbers are kept by: its id, name
// and scope (nil on a server without accounts).
type usageActivityAccount struct {
	id, name string
	scope    *identity.Scope
}

// activityAccounts is every account of the server: on one without accounts
// the one unnamed account.
func (s *Server) activityAccounts() []usageActivityAccount {
	if !s.multiuser() {
		return []usageActivityAccount{{}}
	}
	var out []usageActivityAccount
	for id, name := range s.usageAccountNames() {
		scope := identity.LocalScope(name)
		out = append(out, usageActivityAccount{id: id, name: name, scope: &scope})
	}
	return out
}

// accountActivity counts what each account did between the two days. An
// account the server no longer knows (deleted) that has numbers is kept
// under its id, without a name.
func (m *Manager) accountActivity(ctx context.Context, accounts []usageActivityAccount, from, to string) ([]usageActivityRow, error) {
	fromMs, toMs := dayBounds(from, to)
	if fromMs <= 0 || toMs <= 0 {
		return nil, errors.New("the period needs a first and a last day")
	}
	rows := map[string]*usageActivityRow{}
	row := func(account string) *usageActivityRow {
		if rows[account] == nil {
			rows[account] = &usageActivityRow{Account: account}
		}
		return rows[account]
	}
	byKey := map[string]string{} // owner key -> account id
	for _, a := range accounts {
		row(a.id).Name = a.name
		byKey[sessionResultOwnerKey(a.scope)] = a.id
	}
	accountOf := func(owner *identity.Scope) string {
		if owner == nil {
			return ""
		}
		return owner.SubjectID
	}

	// Conversations, from the bindings and the session list.
	owners := m.studio.conversationOwners()
	for _, o := range owners {
		if o.owner != nil {
			byKey[sessionResultOwnerKey(o.owner)] = accountOf(o.owner)
		}
	}
	infos, err := session.List(m.cfg.SessionDir)
	if err != nil {
		return nil, err
	}
	var bound []session.Info
	for _, info := range infos {
		if o, ok := owners[info.ID]; ok && !o.assistant && info.Messages > 0 && !m.studio.isSuper(o.agentID) {
			bound = append(bound, info)
		}
	}
	background := m.assistantBackgroundRecords(bound)
	agents := map[string]map[string]bool{}
	for _, info := range bound {
		if background[info.ID] || info.Updated < fromMs || info.Created > toMs {
			continue
		}
		o := owners[info.ID]
		account := accountOf(o.owner)
		r := row(account)
		r.Conversations++
		if info.Created >= fromMs {
			r.Started++
		}
		if agents[account] == nil {
			agents[account] = map[string]bool{}
		}
		agents[account][o.agentID] = true
	}
	for account, set := range agents {
		row(account).Agents = len(set)
	}

	// Scheduled tasks' and watches' runs.
	if m.taskRuns != nil {
		if db, err := m.taskRuns.database(false); err == nil && db != nil {
			runs, err := db.List(taskqueue.Filter{})
			if err != nil {
				return nil, err
			}
			for _, run := range runs {
				if run.WorkflowID != "" || run.Source != "schedule" && run.Source != "sentinel" || run.CreatedAt < fromMs || run.CreatedAt > toMs {
					continue
				}
				account, ok := byKey[run.OwnerID]
				if !ok {
					continue
				}
				r := row(account)
				r.TaskRuns++
				if failedRun(run.Status) {
					r.TaskFailed++
				}
			}
		}
	}

	// Web services' new versions: every one stored in the period, whole or
	// only its record (webunit/records.go), as the service's version list has
	// them.
	if m.cfg.WebServices != nil {
		if host := webunit.Of(m.cfg.WebServices); host != nil {
			for key, account := range byKey {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				views, err := host.Units(ctx, key, nil)
				if err != nil {
					continue
				}
				for _, v := range views {
					_, history, err := host.History(ctx, key, v.ID)
					if err != nil {
						continue
					}
					for _, e := range history {
						stored, ok := e.Stored()
						if at := stored.CreatedAt.UnixMilli(); !ok || at < fromMs || at > toMs {
							continue
						}
						r := row(account)
						r.WebVersions++
						if o := stored.Outcome; o != nil && (o.State == "failed" || o.State == "rolled-back") {
							r.WebFailed++
						}
					}
				}
			}
		}
	}

	// Model usage, as the usage page counts it.
	var usage []usageDayRow
	if m.usage != nil {
		usage = m.usage.rows(from, to, nil)
	}
	for _, u := range usage {
		r := row(u.Account)
		r.Calls += u.Calls
		r.Tokens += u.Input + u.Output
		r.Cost += u.Cost
		r.PricedCalls += u.PricedCalls
	}

	out := make([]usageActivityRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name+"\x00"+out[i].Account < out[j].Name+"\x00"+out[j].Account })
	return out, nil
}

// conversationOwner is a conversation's account and Agent, and whether it
// is an assistant window.
type conversationOwner struct {
	owner     *identity.Scope
	agentID   string
	assistant bool
}

// conversationOwners is every bound conversation's owner.
func (s *studioStore) conversationOwners() map[string]conversationOwner {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]conversationOwner, len(s.data.Bindings))
	for id, b := range s.data.Bindings {
		out[id] = conversationOwner{owner: copyScope(b.Owner), agentID: b.Agent.ID,
			assistant: b.Assistant != nil && (b.Assistant.Role == assistantRoleRouter || b.Assistant.Role == assistantRoleSuper)}
	}
	return out
}

// handleUsageActivity is GET /api/usage/activity, behind the admin gate. The
// period is the usage page's: days, at most usageMaxDays, the last seven by
// default.
func (s *Server) handleUsageActivity(w http.ResponseWriter, r *http.Request) {
	book := s.mgr.usage
	if book == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("用量记录不可用"))
		return
	}
	q := r.URL.Query()
	to := q.Get("to")
	if to == "" {
		to = book.todayDay()
	}
	toDay, err := time.ParseInLocation(usageDayLayout, to, time.Local)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("to 要写成 2026-11-16 这样"))
		return
	}
	from := q.Get("from")
	if from == "" {
		from = toDay.AddDate(0, 0, -6).Format(usageDayLayout)
	}
	fromDay, err := time.ParseInLocation(usageDayLayout, from, time.Local)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("from 要写成 2026-11-10 这样"))
		return
	}
	if fromDay.After(toDay) {
		writeErr(w, http.StatusBadRequest, errors.New("from 不能晚于 to"))
		return
	}
	if fromDay.AddDate(0, 0, usageMaxDays).Before(toDay.AddDate(0, 0, 1)) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("一次最多看 %d 天", usageMaxDays))
		return
	}
	rows, err := s.mgr.accountActivity(r.Context(), s.activityAccounts(), from, to)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "accounts_enabled": s.multiuser(), "rows": rows})
}
