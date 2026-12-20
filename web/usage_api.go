package web

// The usage page's endpoints (docs/parity-20261115.md, item 7; the ledger is
// usage_ledger.go). An ordinary account reads its own usage and nothing of
// anyone else's; an administrator reads everyone's and sets the line quotas.
// On a server without accounts the one token holder is the administrator.
//
//	GET /api/usage?from=2026-11-10&to=2026-11-16[&account=<id>]
//	GET /api/usage/lines
//	PUT /api/usage/quotas   (administrators)
//
// Days are the server's local days. Costs are in whatever unit the model
// prices were declared in (llm.Price): the server names no currency.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
)

// usageMaxDays is the longest span one read covers.
const usageMaxDays = 92

// usageCaller is who is asking: whether they read everyone's usage, and
// their own account. ok is false for a caller who may read nothing.
func (s *Server) usageCaller(r *http.Request) (admin bool, self string, ok bool) {
	if !s.multiuser() {
		return true, "", true
	}
	id, found := identityFrom(r)
	if !found {
		return false, "", false
	}
	if s.adminRequest(r) {
		return true, id.Scope.SubjectID, true
	}
	if id.Scope.SubjectID == "" {
		return false, "", false
	}
	return false, id.Scope.SubjectID, true
}

// usageCallerWho is the account a request's own model calls are written
// against (generated starters and icons).
func (s *Server) usageCallerWho(r *http.Request) usageWho {
	if scope, ok := s.ownerScope(r); ok {
		return usageWho{Account: scope.SubjectID}
	}
	return usageWho{}
}

// usageAccountNames maps account ids to names, for the accounts this server
// knows by name. An id it does not know is an account since deleted.
func (s *Server) usageAccountNames() map[string]string {
	names := map[string]string{}
	if !s.multiuser() {
		return names
	}
	names[identity.LocalSubject(bootstrapUser)] = bootstrapUser
	s.auth.mu.RLock()
	for _, u := range s.auth.users {
		names[identity.LocalSubject(u.Username)] = u.Username
	}
	s.auth.mu.RUnlock()
	return names
}

type usageAccountLabel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type usageAgentLabel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// handleUsage is GET /api/usage: the sums by day, account, Agent, line and
// model over a span of days (the last seven by default), and their total.
func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	book := s.mgr.usage
	if book == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("用量记录不可用"))
		return
	}
	admin, self, ok := s.usageCaller(r)
	if !ok {
		writeErr(w, http.StatusForbidden, errors.New("无法确认是哪个账号"))
		return
	}
	q := r.URL.Query()
	today := book.todayDay()
	to := q.Get("to")
	if to == "" {
		to = today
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
	account := q.Get("account")
	if !admin && account != "" && account != self {
		writeErr(w, http.StatusForbidden, errors.New("只能看自己账号的用量"))
		return
	}
	keep := func(k usageKey) bool {
		if !admin {
			return k.Account == self
		}
		return account == "" || k.Account == account
	}
	rows := book.rows(from, to, keep)
	if rows == nil {
		rows = []usageDayRow{}
	}
	var total usageSum
	accountIDs, agentIDs := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		total.merge(row.usageSum)
		accountIDs[row.Account] = true
		if row.Agent != "" {
			agentIDs[row.Agent] = true
		}
	}
	if s.multiuser() && self != "" {
		accountIDs[self] = true
	}
	names := s.usageAccountNames()
	accounts := make([]usageAccountLabel, 0, len(accountIDs))
	for id := range accountIDs {
		accounts = append(accounts, usageAccountLabel{ID: id, Name: names[id]})
	}
	sort.Slice(accounts, func(i, j int) bool {
		return accounts[i].Name+"\x00"+accounts[i].ID < accounts[j].Name+"\x00"+accounts[j].ID
	})
	agents := make([]usageAgentLabel, 0, len(agentIDs))
	for id := range agentIDs {
		label := usageAgentLabel{ID: id}
		if a, ok := s.mgr.studio.get(id); ok {
			label.Name = a.Name
		}
		agents = append(agents, label)
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Name+"\x00"+agents[i].ID < agents[j].Name+"\x00"+agents[j].ID })
	zone, _ := time.Now().Zone()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"from": from, "to": to, "today": today, "timezone": time.Local.String(), "zone": zone,
		"admin": admin, "accounts_enabled": s.multiuser(), "self": self,
		"accounts": accounts, "agents": agents, "rows": rows, "total": total,
	})
}

// usageLine is one line as the usage page shows it: its windows, and for an
// administrator whether it is configured at all. Windows holds usageWindow
// values for an administrator and usageWindowShare values for anyone else.
type usageLine struct {
	Line       string `json:"line"`
	Configured bool   `json:"configured,omitempty"`
	Windows    []any  `json:"windows"`
}

// usageWindowShare is a window as an account that is not an administrator
// sees it: how far it is used, not of what. An amount would tell them what
// the other accounts on the line spent.
type usageWindowShare struct {
	ID      string  `json:"id"`
	Line    string  `json:"line"`
	Hours   int     `json:"hours"`
	Metric  string  `json:"metric"`
	Percent float64 `json:"percent"`
	State   string  `json:"state"`
}

// usageLines lists the lines and their windows. An administrator sees every
// configured line, every line called in the last month and every line with a
// quota, with limits and amounts. Anyone else sees only the lines that have
// quotas, each window as a usageWindowShare.
func (s *Server) usageLines(admin bool) []usageLine {
	book := s.mgr.usage
	byLine := map[string]*usageLine{}
	get := func(name string) *usageLine {
		if byLine[name] == nil {
			byLine[name] = &usageLine{Line: name, Windows: []any{}}
		}
		return byLine[name]
	}
	for _, win := range book.windows() {
		l := get(win.Line)
		if admin {
			l.Windows = append(l.Windows, win)
		} else {
			l.Windows = append(l.Windows, usageWindowShare{ID: win.ID, Line: win.Line, Hours: win.Hours, Metric: win.Metric, Percent: win.Percent, State: win.State})
		}
	}
	if admin {
		for name := range config.Providers() {
			get(name).Configured = true
		}
		for _, name := range book.linesSeen() {
			get(name)
		}
	}
	out := make([]usageLine, 0, len(byLine))
	for _, l := range byLine {
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

func (s *Server) writeUsageLines(w http.ResponseWriter, admin bool) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"admin": admin, "lines": s.usageLines(admin),
		"warn_percent": usageWarnPercent, "rearm_percent": usageRearmPercent,
		"max_window_hours": usageMaxWindowHours,
		"metrics":          []string{usageMetricRequests, usageMetricTokens, usageMetricCost},
	})
}

// handleUsageLines is GET /api/usage/lines.
func (s *Server) handleUsageLines(w http.ResponseWriter, r *http.Request) {
	if s.mgr.usage == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("用量记录不可用"))
		return
	}
	admin, _, ok := s.usageCaller(r)
	if !ok {
		writeErr(w, http.StatusForbidden, errors.New("无法确认是哪个账号"))
		return
	}
	s.writeUsageLines(w, admin)
}

// handleUsageQuotas is PUT /api/usage/quotas, behind the admin gate: the
// whole list of windows, replacing the one before. A line must be one the
// server is configured with.
func (s *Server) handleUsageQuotas(w http.ResponseWriter, r *http.Request) {
	book := s.mgr.usage
	if book == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("用量记录不可用"))
		return
	}
	var in struct {
		Quotas []usageQuota `json:"quotas"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求体要是 {\"quotas\": [...]}"))
		return
	}
	providers := config.Providers()
	for _, q := range in.Quotas {
		if _, ok := providers[q.Line]; !ok {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("没有叫 %q 的线路", q.Line))
			return
		}
	}
	if err := book.setQuotas(in.Quotas); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.writeUsageLines(w, true)
}

// usageAlert tells the administrators that a line's window has gone past the
// warning line: a log line, and a nudge on their activity streams that says
// only "usage" — the page asks GET /api/usage/lines, which checks who may see
// what.
func (s *Server) usageAlert(a usageAlert) {
	fmt.Fprintf(os.Stderr, "usage: line %s, %dh window by %s at %.1f%% (%g of %g)\n", a.Line, a.Hours, a.Metric, a.Percent, a.Used, a.Limit)
	if !s.multiuser() {
		return
	}
	names := []string{bootstrapUser}
	s.auth.mu.RLock()
	for _, u := range s.auth.users {
		if u.Username != bootstrapUser {
			names = append(names, u.Username)
		}
	}
	s.auth.mu.RUnlock()
	admins := names[:0]
	for _, name := range names {
		if s.auth.isAdmin(name) {
			admins = append(admins, name)
		}
	}
	s.activity.publish(admins, activityNudge{Kind: "usage", What: "quota"})
}
