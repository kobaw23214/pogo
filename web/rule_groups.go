package web

// Rule groups (2026-12-04): the command rules a person sees, kept in groups.
//
// A group has a name, one effect, a switch, and rules. There are three kinds:
//
//   - custom: made in the rules dialog, with a name and an effect (allow, ask,
//     deny) that stays what it was made with. Its rules are regex rules
//     (policy_rules_regex.go).
//   - saved: one per effect — "saved-allow", "saved-ask", "saved-deny" — for
//     the rules a confirmation card saves ("以后都允许", "总是拒绝") and the
//     ones saved before groups. Those stay in the files they always were in
//     (<agent>.rules.json, <agent>.rules-ask-deny.json) in the shape they
//     always had, so a server from before groups goes on reading them; a
//     prefix one is shown and matched as the pattern it reads as
//     (prefixPattern). A regex rule may be added to one too. It is named by
//     the page until a person names it, and listed while it holds a rule.
//   - preset: the checks of auto mode (auto_rules.go), each its built-in
//     recognizer and the rules it ships with. Nothing in one can be added,
//     deleted or renamed; its switch is the check's.
//
// What is new is in <agent>.rule-groups.json: the custom groups, every
// group's regex rules, and the saved groups' names and switches. A server
// from before groups never reads it. Rolled back, the card-saved rules apply
// as they always did, a saved group switched off is on again, and no regex
// rule applies: what a custom group refused or asked about is then run or
// asked about as the mode has it. Nothing is rewritten when a server starts:
// a file from before groups is read as it is.
//
// Group conversations neither keep rules nor use them, as before.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

// Group kinds and the ids of the saved groups.
const (
	GroupCustom = "custom"
	GroupSaved  = "saved"
	GroupPreset = "preset"

	groupSavedAllow = "saved-allow"
	groupSavedAsk   = "saved-ask"
	groupSavedDeny  = "saved-deny"

	// EffectConfirm is a preset group's effect: confirm in auto mode.
	EffectConfirm = "confirm"

	maxRuleGroups     = 50
	maxGroupRules     = 200 // regex rules, all groups together
	maxGroupNameRunes = 40
)

var (
	errGroupName     = fmt.Errorf("a group's name is 1 to %d characters on one line", maxGroupNameRunes)
	errGroupEffect   = errors.New(`effect must be "allow", "ask" or "deny"`)
	errGroupTooMany  = fmt.Errorf("at most %d rule groups per Agent", maxRuleGroups)
	errGroupNotFound = errors.New("no such rule group")
	errGroupLocked   = errors.New("a preset rule group can only be switched on or off")
	errGroupRules    = fmt.Errorf("at most %d rules in rule groups per Agent", maxGroupRules)
)

// RuleGroup is a group as the rules endpoint lists it.
type RuleGroup struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Name is what a person named it; "" for a saved or preset group the
	// page names in its own words.
	Name string `json:"name,omitempty"`
	// Effect is "allow", "ask" or "deny", or "confirm" for a preset group.
	Effect    string `json:"effect"`
	Enabled   bool   `json:"enabled"`
	CreatedAt int64  `json:"created_at,omitempty"`
	// Builtin marks a preset group, decided first by its recognizer.
	Builtin bool        `json:"builtin,omitempty"`
	Rules   []GroupRule `json:"rules"`
}

// GroupRule is one rule of a group as the rules endpoint lists it.
type GroupRule struct {
	ID string `json:"id"`
	// Kind is "regex", or "exact" for a card's "this command".
	Kind    string `json:"kind"`
	Pattern string `json:"pattern,omitempty"`
	Command string `json:"command,omitempty"`
	Workdir string `json:"workdir,omitempty"`
	// Prefix is the program and subcommand a card saved, which Pattern
	// reads as: "go test" for ^go test( |$).
	Prefix    []string `json:"prefix,omitempty"`
	Note      string   `json:"note,omitempty"`
	CreatedAt int64    `json:"created_at,omitempty"`
	// Source is where it came from: "card", "list" or "preset".
	Source string `json:"source,omitempty"`
	// Locked: it cannot be deleted (a preset's).
	Locked bool `json:"locked,omitempty"`
}

// Storage.

type groupsData struct {
	Version int           `json:"version"`
	Groups  []storedGroup `json:"groups"`
}

type storedGroup struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Effect string `json:"effect"`
	// Off is a group switched off.
	Off       bool         `json:"off,omitempty"`
	CreatedAt int64        `json:"created_at,omitempty"`
	Rules     []storedRule `json:"rules,omitempty"`
}

type storedRule struct {
	ID        string `json:"id"`
	Pattern   string `json:"pattern"`
	Note      string `json:"note,omitempty"`
	CreatedAt int64  `json:"created_at"`
	Session   string `json:"session,omitempty"`
}

// groupFile is one groups file in memory; like ruleFile, read once and kept.
type groupFile struct {
	mu     sync.Mutex
	loaded bool
	data   groupsData
}

var groupFiles sync.Map // path -> *groupFile

func groupFileAt(path string) *groupFile {
	f, _ := groupFiles.LoadOrStore(path, &groupFile{})
	return f.(*groupFile)
}

func (f *groupFile) loadLocked(path string) {
	if f.loaded {
		return
	}
	f.loaded = true
	f.data = groupsData{Version: 1}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var read groupsData
	if json.Unmarshal(raw, &read) == nil && read.Version == 1 {
		f.data = read
	}
}

func (f *groupFile) saveLocked(path string, data groupsData) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data.Version = 1
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".rule-groups-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(raw)
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	f.data = data
	return nil
}

// clone copies the data deeply enough to change it and save it.
func (d groupsData) clone() groupsData {
	out := groupsData{Version: d.Version, Groups: make([]storedGroup, len(d.Groups))}
	for i, g := range d.Groups {
		g.Rules = slices.Clone(g.Rules)
		out.Groups[i] = g
	}
	return out
}

func (m *Manager) groupsPath(owner *identity.Scope, agentID string) (string, error) {
	path, err := m.rulesPath(owner, agentID)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(path, ".rules.json") + ".rule-groups.json", nil
}

func (m *Manager) readGroups(owner *identity.Scope, agentID string) groupsData {
	path, err := m.groupsPath(owner, agentID)
	if err != nil {
		return groupsData{Version: 1}
	}
	f := groupFileAt(path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadLocked(path)
	return f.data.clone()
}

// editGroups changes the groups file under its lock.
func (m *Manager) editGroups(owner *identity.Scope, agentID string, change func(*groupsData) error) error {
	path, err := m.groupsPath(owner, agentID)
	if err != nil {
		return err
	}
	f := groupFileAt(path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadLocked(path)
	data := f.data.clone()
	if err := change(&data); err != nil {
		return err
	}
	return f.saveLocked(path, data)
}

// Ids and words.

func newRuleID(prefix string) string {
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	return prefix + hex.EncodeToString(id)
}

// groupEffect reads a group's effect off the wire: "allow", "ask" or "deny".
func groupEffect(effect string) (string, error) {
	switch strings.TrimSpace(effect) {
	case "allow":
		return "allow", nil
	case EffectAsk:
		return EffectAsk, nil
	case EffectDeny:
		return EffectDeny, nil
	}
	return "", errGroupEffect
}

// storedEffect is a group's effect as rules carry it: allow is "".
func storedEffect(groupEffect string) string {
	if groupEffect == "allow" {
		return EffectAllow
	}
	return groupEffect
}

// wireEffect is a rule's effect as groups say it.
func wireEffect(effect string) string {
	if effect == EffectAllow {
		return "allow"
	}
	return effect
}

func savedGroupID(effect string) string {
	switch effect {
	case EffectAsk:
		return groupSavedAsk
	case EffectDeny:
		return groupSavedDeny
	}
	return groupSavedAllow
}

func savedGroupEffect(id string) (string, bool) {
	switch id {
	case groupSavedAllow:
		return EffectAllow, true
	case groupSavedAsk:
		return EffectAsk, true
	case groupSavedDeny:
		return EffectDeny, true
	}
	return "", false
}

// normalizeGroupName checks a name; empty is refused unless empty may be.
func normalizeGroupName(name string, mayBeEmpty bool) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" && mayBeEmpty {
		return "", nil
	}
	if n == "" || utf8.RuneCountInString(n) > maxGroupNameRunes || strings.ContainsAny(n, "\x00\n\r\t") || !utf8.ValidString(n) {
		return "", errGroupName
	}
	return n, nil
}

func effectRank(effect string) int {
	switch effect {
	case EffectDeny:
		return 0
	case EffectAsk:
		return 1
	case "allow":
		return 2
	}
	return 3
}

// Listing.

// legacyRule is a card-saved rule as a group lists it.
func legacyRule(r SavedRule) (GroupRule, bool) {
	spec, err := r.RuleSpec.normalize()
	if err != nil {
		return GroupRule{}, false
	}
	source := "list"
	if r.Session != "" {
		source = "card"
	}
	out := GroupRule{ID: r.ID, CreatedAt: r.CreatedAt, Source: source}
	switch spec.Kind {
	case RuleExact:
		out.Kind, out.Command, out.Workdir = RuleExact, spec.Command, spec.Workdir
	case RulePrefix:
		out.Kind, out.Pattern, out.Prefix = RuleRegex, prefixPattern(spec.Prefix), spec.Prefix
	default:
		return GroupRule{}, false
	}
	return out, true
}

// legacyByEffect is the card-saved rules of each effect, oldest first.
func (m *Manager) legacyByEffect(owner *identity.Scope, agentID string) map[string][]SavedRule {
	out := map[string][]SavedRule{}
	for _, r := range append(m.savedRules(owner, agentID), m.restrictRules(owner, agentID)...) {
		effect, err := normalEffect(r.Effect)
		if err != nil {
			continue
		}
		out[effect] = append(out[effect], r)
	}
	return out
}

// ruleGroups lists an account's groups for an Agent, in the order the page
// shows them: deny, ask, allow (the order they are decided in), a custom
// group before the saved one of its effect; then the presets.
func (m *Manager) ruleGroups(owner *identity.Scope, agentID string) ([]RuleGroup, error) {
	settings, err := m.autoApprovalSettings(owner, agentID)
	if err != nil {
		return nil, err
	}
	return m.ruleGroupsWithChecks(owner, agentID, settings.checks), nil
}

func (m *Manager) ruleGroupsWithChecks(owner *identity.Scope, agentID string, checks []AutoApprovalCheck) []RuleGroup {
	data := m.readGroups(owner, agentID)
	legacy := m.legacyByEffect(owner, agentID)
	stored := map[string]storedGroup{}
	var out []RuleGroup
	for _, g := range data.Groups {
		stored[g.ID] = g
		if _, saved := savedGroupEffect(g.ID); saved {
			continue
		}
		group := RuleGroup{ID: g.ID, Kind: GroupCustom, Name: g.Name, Effect: g.Effect, Enabled: !g.Off, CreatedAt: g.CreatedAt, Rules: []GroupRule{}}
		for _, r := range g.Rules {
			group.Rules = append(group.Rules, GroupRule{ID: r.ID, Kind: RuleRegex, Pattern: r.Pattern, Note: r.Note, CreatedAt: r.CreatedAt, Source: "list"})
		}
		out = append(out, group)
	}
	for _, effect := range []string{EffectDeny, EffectAsk, EffectAllow} {
		id := savedGroupID(effect)
		g := stored[id]
		group := RuleGroup{ID: id, Kind: GroupSaved, Name: g.Name, Effect: wireEffect(effect), Enabled: !g.Off, Rules: []GroupRule{}}
		for _, r := range legacy[effect] {
			if rule, ok := legacyRule(r); ok {
				group.Rules = append(group.Rules, rule)
			}
		}
		for _, r := range g.Rules {
			group.Rules = append(group.Rules, GroupRule{ID: r.ID, Kind: RuleRegex, Pattern: r.Pattern, Note: r.Note, CreatedAt: r.CreatedAt, Source: "list"})
		}
		if len(group.Rules) == 0 {
			continue
		}
		sort.SliceStable(group.Rules, func(i, j int) bool { return group.Rules[i].CreatedAt < group.Rules[j].CreatedAt })
		out = append(out, group)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ra, rb := effectRank(a.Effect), effectRank(b.Effect); ra != rb {
			return ra < rb
		}
		if (a.Kind == GroupSaved) != (b.Kind == GroupSaved) {
			return b.Kind == GroupSaved
		}
		return a.CreatedAt < b.CreatedAt
	})
	for _, check := range checks {
		group := RuleGroup{ID: check.ID, Kind: GroupPreset, Effect: EffectConfirm, Enabled: check.Enabled, Builtin: true, Rules: []GroupRule{}}
		for _, r := range check.Rules {
			group.Rules = append(group.Rules, GroupRule{ID: r.ID, Kind: RuleRegex, Pattern: r.Pattern, Source: "preset", Locked: true})
		}
		out = append(out, group)
	}
	return out
}

// groupRules are the rules a conversation is judged by: the card-saved ones
// of every saved group that is on, and the regex rules of every group that
// is on, each with its group's effect and name.
func (m *Manager) groupRules(owner *identity.Scope, agentID string) []SavedRule {
	data := m.readGroups(owner, agentID)
	off := map[string]bool{}
	names := map[string]string{}
	for _, g := range data.Groups {
		off[g.ID], names[g.ID] = g.Off, g.Name
	}
	var out []SavedRule
	for _, r := range append(m.savedRules(owner, agentID), m.restrictRules(owner, agentID)...) {
		effect, err := normalEffect(r.Effect)
		if err != nil {
			continue
		}
		id := savedGroupID(effect)
		if off[id] {
			continue
		}
		r.Group, r.GroupName = id, names[id]
		out = append(out, r)
	}
	for _, g := range data.Groups {
		if g.Off {
			continue
		}
		effect := storedEffect(g.Effect)
		if saved, ok := savedGroupEffect(g.ID); ok {
			effect = saved
		} else if _, err := groupEffect(g.Effect); err != nil {
			continue
		}
		for _, r := range g.Rules {
			out = append(out, SavedRule{ID: r.ID, RuleSpec: RuleSpec{Kind: RuleRegex, Pattern: r.Pattern, Note: r.Note, Effect: effect},
				CreatedAt: r.CreatedAt, Session: r.Session, Group: g.ID, GroupName: g.Name})
		}
	}
	return out
}

// Changes.

// createGroup makes a custom group.
func (m *Manager) createGroup(owner *identity.Scope, agentID, name, effect string) (RuleGroup, error) {
	n, err := normalizeGroupName(name, false)
	if err != nil {
		return RuleGroup{}, err
	}
	e, err := groupEffect(effect)
	if err != nil {
		return RuleGroup{}, err
	}
	g := storedGroup{ID: newRuleID("g"), Name: n, Effect: e, CreatedAt: time.Now().UnixMilli()}
	err = m.editGroups(owner, agentID, func(d *groupsData) error {
		custom := 0
		for _, have := range d.Groups {
			if _, saved := savedGroupEffect(have.ID); !saved {
				custom++
			}
		}
		if custom >= maxRuleGroups {
			return errGroupTooMany
		}
		d.Groups = append(d.Groups, g)
		return nil
	})
	if err != nil {
		return RuleGroup{}, err
	}
	return RuleGroup{ID: g.ID, Kind: GroupCustom, Name: g.Name, Effect: g.Effect, Enabled: true, CreatedAt: g.CreatedAt, Rules: []GroupRule{}}, nil
}

// updateGroup renames a group or switches it, and lists it as it is then. A
// saved group's name may be emptied, which gives it back its page's name; a
// preset group only switches.
func (m *Manager) updateGroup(owner *identity.Scope, agentID, id string, name *string, enabled *bool) (RuleGroup, error) {
	if isPresetGroup(id) {
		if name != nil {
			return RuleGroup{}, errGroupLocked
		}
		if enabled != nil {
			if _, err := m.setAutoApprovalCheck(owner, agentID, id, *enabled); err != nil {
				return RuleGroup{}, err
			}
		}
		return m.groupByID(owner, agentID, id)
	}
	_, saved := savedGroupEffect(id)
	var newName string
	if name != nil {
		n, err := normalizeGroupName(*name, saved)
		if err != nil {
			return RuleGroup{}, err
		}
		newName = n
	}
	err := m.editGroups(owner, agentID, func(d *groupsData) error {
		i := slices.IndexFunc(d.Groups, func(g storedGroup) bool { return g.ID == id })
		if i < 0 {
			if !saved {
				return errGroupNotFound
			}
			effect, _ := savedGroupEffect(id)
			d.Groups = append(d.Groups, storedGroup{ID: id, Effect: wireEffect(effect)})
			i = len(d.Groups) - 1
		}
		if name != nil {
			d.Groups[i].Name = newName
		}
		if enabled != nil {
			d.Groups[i].Off = !*enabled
		}
		return nil
	})
	if err != nil {
		return RuleGroup{}, err
	}
	return m.groupByID(owner, agentID, id)
}

func isPresetGroup(id string) bool {
	return slices.ContainsFunc(defaultAutoApprovalChecks(), func(c AutoApprovalCheck) bool { return c.ID == id })
}

// groupByID lists one group; a saved group with no rules is listed empty.
func (m *Manager) groupByID(owner *identity.Scope, agentID, id string) (RuleGroup, error) {
	groups, err := m.ruleGroups(owner, agentID)
	if err != nil {
		return RuleGroup{}, err
	}
	if i := slices.IndexFunc(groups, func(g RuleGroup) bool { return g.ID == id }); i >= 0 {
		return groups[i], nil
	}
	if effect, saved := savedGroupEffect(id); saved {
		data := m.readGroups(owner, agentID)
		g := storedGroup{}
		if j := slices.IndexFunc(data.Groups, func(s storedGroup) bool { return s.ID == id }); j >= 0 {
			g = data.Groups[j]
		}
		return RuleGroup{ID: id, Kind: GroupSaved, Name: g.Name, Effect: wireEffect(effect), Enabled: !g.Off, Rules: []GroupRule{}}, nil
	}
	return RuleGroup{}, errGroupNotFound
}

// deleteGroup deletes a custom group with its rules, or every rule of a
// saved group and what it was named and switched to. A preset is refused.
func (m *Manager) deleteGroup(owner *identity.Scope, agentID, id string) error {
	if isPresetGroup(id) {
		return errGroupLocked
	}
	effect, saved := savedGroupEffect(id)
	found := false
	err := m.editGroups(owner, agentID, func(d *groupsData) error {
		i := slices.IndexFunc(d.Groups, func(g storedGroup) bool { return g.ID == id })
		if i >= 0 {
			found = true
			d.Groups = slices.Delete(d.Groups, i, i+1)
		}
		if i < 0 && !saved {
			return errGroupNotFound
		}
		return nil
	})
	if err != nil || !saved {
		return err
	}
	// The card-saved rules of that effect, from the file they are in.
	path, err := m.rulesPathFor(owner, agentID, effect)
	if err != nil {
		return err
	}
	f := ruleFileAt(path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadLocked(path)
	kept := slices.DeleteFunc(slices.Clone(f.rules), func(r SavedRule) bool {
		e, err := normalEffect(r.Effect)
		return err == nil && e == effect
	})
	if len(kept) == len(f.rules) {
		if !found {
			return errGroupNotFound
		}
		return nil
	}
	return f.saveLocked(path, kept)
}

// addGroupRule adds a regex rule to a custom or saved group, or returns the
// rule with that pattern already in it.
func (m *Manager) addGroupRule(owner *identity.Scope, agentID, id, pattern, note, session string) (GroupRule, error) {
	if isPresetGroup(id) {
		return GroupRule{}, errGroupLocked
	}
	group, err := m.groupByID(owner, agentID, id)
	if err != nil {
		return GroupRule{}, err
	}
	spec, err := RuleSpec{Kind: RuleRegex, Pattern: pattern, Note: note, Effect: storedEffect(group.Effect)}.normalize()
	if err != nil {
		return GroupRule{}, err
	}
	if patternCarriesSecret(spec.Pattern) || tokenShaped(spec.Note) {
		return GroupRule{}, errRuleSecret
	}
	rule := storedRule{ID: newRuleID("r"), Pattern: spec.Pattern, Note: spec.Note, CreatedAt: time.Now().UnixMilli(), Session: session}
	err = m.editGroups(owner, agentID, func(d *groupsData) error {
		total := 0
		for _, g := range d.Groups {
			total += len(g.Rules)
		}
		i := slices.IndexFunc(d.Groups, func(g storedGroup) bool { return g.ID == id })
		if i < 0 {
			if group.Kind != GroupSaved {
				return errGroupNotFound
			}
			d.Groups = append(d.Groups, storedGroup{ID: id, Effect: group.Effect})
			i = len(d.Groups) - 1
		}
		if j := slices.IndexFunc(d.Groups[i].Rules, func(r storedRule) bool { return r.Pattern == spec.Pattern }); j >= 0 {
			rule = d.Groups[i].Rules[j]
			return errDuplicateRule
		}
		if total >= maxGroupRules {
			return errGroupRules
		}
		d.Groups[i].Rules = append(d.Groups[i].Rules, rule)
		return nil
	})
	if errors.Is(err, errDuplicateRule) {
		err = nil
	}
	if err != nil {
		return GroupRule{}, err
	}
	return GroupRule{ID: rule.ID, Kind: RuleRegex, Pattern: rule.Pattern, Note: rule.Note, CreatedAt: rule.CreatedAt, Source: "list"}, nil
}

// errDuplicateRule stops an edit that would add a rule already there.
var errDuplicateRule = errors.New("the rule is already in the group")

// deleteGroupRule removes a regex rule from whichever group holds it.
func (m *Manager) deleteGroupRule(owner *identity.Scope, agentID, ruleID string) error {
	found := false
	err := m.editGroups(owner, agentID, func(d *groupsData) error {
		for i := range d.Groups {
			if j := slices.IndexFunc(d.Groups[i].Rules, func(r storedRule) bool { return r.ID == ruleID }); j >= 0 {
				d.Groups[i].Rules = slices.Delete(d.Groups[i].Rules, j, j+1)
				found = true
				return nil
			}
		}
		return errRuleNotFound
	})
	if !found && err == nil {
		err = errRuleNotFound
	}
	return err
}

// Trying a command against the groups.

// ruleTest is what trying a command says: for every group whether it
// matches; for the group asked about, how it reads the command; and what
// the groups together do with it.
type ruleTest struct {
	Verdict ruleVerdict `json:"verdict"`
	Groups  []groupTest `json:"groups"`
	Detail  *groupRead  `json:"detail,omitempty"`
	// Draft is what is wrong with the pattern being written; absent when it
	// is a pattern the group may have (it is then matched as rule "draft").
	Draft *ruleProblem `json:"draft,omitempty"`
}

type ruleVerdict struct {
	// Effect is "deny", "ask", "allow", or "" when no group of the account's
	// decides the command.
	Effect string `json:"effect"`
	Group  string `json:"group,omitempty"`
	Rule   string `json:"rule,omitempty"`
	// Presets are the preset groups that would still confirm it in auto
	// mode (when no group of the account's denies or asks).
	Presets []string `json:"presets,omitempty"`
}

type groupTest struct {
	ID      string `json:"id"`
	Matched bool   `json:"matched"`
	// Rule is the rule that matched (an allow group's first), "" for the
	// built-in recognizer of a preset; Text is what it matched.
	Rule string `json:"rule,omitempty"`
	Text string `json:"text,omitempty"`
	// Builtin are the parts of the command a preset's recognizer flagged.
	Builtin []string `json:"builtin,omitempty"`
}

// groupRead is how one group reads a command: the pieces it looks at and,
// for each, the rule that matched it.
type groupRead struct {
	Effect string      `json:"effect"`
	Pieces []pieceRead `json:"pieces"`
	// Plain is false for a line an allow group passes over whole (one with
	// a substitution, a redirection to a file, a variable…); Reasons says
	// why.
	Plain   bool     `json:"plain"`
	Reasons []string `json:"reasons,omitempty"`
	// Danger lists what the danger table flags: an allow group passes none.
	Danger []string `json:"danger,omitempty"`
	// Builtin lists what a preset group's recognizer flags, besides its rules.
	Builtin []string `json:"builtin,omitempty"`
	// Result is what the group does with the command: its effect when it
	// decides it, "" when it does not.
	Result string `json:"result"`
}

type pieceRead struct {
	Text     string   `json:"text"`
	Readings []string `json:"readings,omitempty"`
	// Rule is the rule that matched ("draft" for the pattern being
	// written), Reading which text it matched (0 is Text), and Start and
	// End the match in UTF-16 units, for the page to mark.
	Rule    string `json:"rule,omitempty"`
	Reading int    `json:"reading,omitempty"`
	Start   int    `json:"start,omitempty"`
	End     int    `json:"end,omitempty"`
	// Status is "match", "none", or for an allow group "danger" or "never"
	// (a program no allow rule covers).
	Status string `json:"status"`
}

// ruleProblem is a refusal to save a rule, as the page puts it.
type ruleProblem struct {
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
	Expr    string `json:"expr,omitempty"`
	Message string `json:"message"`
}

func problemOf(err error) *ruleProblem {
	p := &ruleProblem{Code: ruleErrorCode(err), Message: err.Error()}
	var se *ruleSyntaxError
	if errors.As(err, &se) {
		p.Detail, p.Expr = se.Detail, se.Expr
	}
	return p
}

// utf16Span converts a byte span of text to UTF-16 units.
func utf16Span(text string, start, end int) (int, int) {
	return len(utf16.Encode([]rune(text[:start]))), len(utf16.Encode([]rune(text[:end])))
}

// testRules tries a command against the account's groups for an Agent. With
// a group, it also says how that group reads the command, and a pattern
// being written for it is matched with the group's rules.
func (m *Manager) testRules(owner *identity.Scope, agentID, command, groupID, draft string) (ruleTest, error) {
	command = strings.TrimSpace(command)
	groups, err := m.ruleGroups(owner, agentID)
	if err != nil {
		return ruleTest{}, err
	}
	out := ruleTest{Groups: []groupTest{}}
	req := bashRequest(command)
	pieces := tools.RulePieces(command)
	readings := readingsOf(pieces)
	danger := tools.DangerousFragments(command)
	line := tools.ParseCommandLine(command)

	var draftRe *pieceMatcher
	if groupID != "" && strings.TrimSpace(draft) != "" {
		g := findGroup(groups, groupID)
		if g == nil {
			return ruleTest{}, errGroupNotFound
		}
		if g.Kind == GroupPreset {
			out.Draft = problemOf(errGroupLocked)
		} else if p, err := normalizePattern(draft, storedEffect(g.Effect)); err != nil {
			out.Draft = problemOf(err)
		} else {
			draftRe = &pieceMatcher{id: "draft", re: compiledPattern(p)}
		}
	}

	for _, g := range groups {
		matchers := groupMatchers(g)
		if g.ID == groupID && draftRe != nil {
			matchers = append(matchers, *draftRe)
		}
		t := groupTest{ID: g.ID}
		switch {
		case command == "":
		case g.Effect == "allow":
			read := allowRead(line, matchers, danger)
			t.Matched = read.Result != ""
			for _, p := range read.Pieces {
				if p.Rule != "" {
					t.Rule, t.Text = p.Rule, p.Text
					break
				}
			}
			if g.ID == groupID {
				read.Effect = g.Effect
				out.Detail = &read
			}
		default:
			read := restrictRead(pieces, readings, matchers, g, command)
			for _, p := range read.Pieces {
				if p.Rule != "" {
					t.Matched, t.Rule, t.Text = true, p.Rule, readingText(p)
					break
				}
			}
			if g.Kind == GroupPreset {
				if found := builtinFinds(g.ID, command, req); len(found) > 0 {
					t.Matched, t.Builtin = true, found
					read.Builtin = found
				}
			}
			if t.Matched {
				read.Result = g.Effect
			}
			if g.ID == groupID {
				read.Effect = g.Effect
				out.Detail = &read
			}
		}
		out.Groups = append(out.Groups, t)
		if !t.Matched || !g.Enabled {
			continue
		}
		switch g.Effect {
		case EffectDeny:
			if out.Verdict.Effect != EffectDeny {
				out.Verdict = ruleVerdict{Effect: EffectDeny, Group: g.ID, Rule: t.Rule}
			}
		case EffectAsk:
			if out.Verdict.Effect == "" || out.Verdict.Effect == "allow" {
				out.Verdict = ruleVerdict{Effect: EffectAsk, Group: g.ID, Rule: t.Rule}
			}
		case "allow":
			if out.Verdict.Effect == "" {
				out.Verdict = ruleVerdict{Effect: "allow", Group: g.ID, Rule: t.Rule}
			}
		case EffectConfirm:
			out.Verdict.Presets = append(out.Verdict.Presets, g.ID)
		}
	}
	// A group of the account's decides before a preset: a deny or an ask
	// in every mode, and an allow covers what a preset would confirm (the
	// danger table's commands it never covers).
	if out.Verdict.Effect != "" {
		out.Verdict.Presets = nil
	}
	if groupID != "" && out.Detail == nil && findGroup(groups, groupID) == nil {
		return ruleTest{}, errGroupNotFound
	}
	return out, nil
}

func findGroup(groups []RuleGroup, id string) *RuleGroup {
	for i := range groups {
		if groups[i].ID == id {
			return &groups[i]
		}
	}
	return nil
}

func bashRequest(command string) agent.GateRequest {
	args, _ := json.Marshal(map[string]string{"command": command})
	return agent.GateRequest{ToolName: "bash", Args: args}
}

// pieceMatcher is one rule of a group, compiled, by id.
type pieceMatcher struct {
	id      string
	re      *regexp.Regexp
	exact   string
	workdir string
}

func groupMatchers(g RuleGroup) []pieceMatcher {
	var out []pieceMatcher
	for _, r := range g.Rules {
		switch r.Kind {
		case RuleRegex:
			if re := compiledPattern(r.Pattern); re != nil {
				out = append(out, pieceMatcher{id: r.ID, re: re})
			}
		case RuleExact:
			out = append(out, pieceMatcher{id: r.ID, exact: r.Command, workdir: r.Workdir})
		}
	}
	return out
}

// readingText is the text a piece's rule matched.
func readingText(p pieceRead) string {
	if p.Reading > 0 && p.Reading <= len(p.Readings) {
		return p.Readings[p.Reading-1]
	}
	return p.Text
}

// restrictRead is how a deny, ask or preset group reads a command: every
// piece with the readings it is matched in, the first rule matching each.
func restrictRead(pieces []tools.RulePiece, readings [][]string, matchers []pieceMatcher, g RuleGroup, command string) groupRead {
	read := groupRead{Plain: true, Pieces: []pieceRead{}}
	for i, p := range pieces {
		pr := pieceRead{Text: p.Text(), Readings: readings[i][1:], Status: "none"}
	pieceLoop:
		for _, mt := range matchers {
			if mt.re == nil {
				continue
			}
			for j, text := range readings[i] {
				if loc := mt.re.FindStringIndex(text); loc != nil {
					pr.Rule, pr.Reading, pr.Status = mt.id, j, "match"
					pr.Start, pr.End = utf16Span(text, loc[0], loc[1])
					break pieceLoop
				}
			}
		}
		read.Pieces = append(read.Pieces, pr)
	}
	// "This command" rules: the whole line, run where a card was answered.
	for _, mt := range matchers {
		if mt.re == nil && mt.exact == command && mt.workdir == "" {
			read.Pieces = append([]pieceRead{{Text: command, Rule: mt.id, Status: "match", End: len(utf16.Encode([]rune(command)))}}, read.Pieces...)
			break
		}
	}
	return read
}

// allowRead is how an allow group reads a command: the commands of a plain
// chain, each matched as written by a rule it may be covered by; it decides
// the command when every one is, and the danger table flags nothing. Without
// a conversation there is no read scope, so a command that only reads is
// not told apart here (the page says so).
func allowRead(line *tools.CommandLine, matchers []pieceMatcher, danger []string) groupRead {
	read := groupRead{Plain: line.PlainChain(), Danger: danger, Pieces: []pieceRead{}}
	for _, k := range line.Kinds() {
		read.Reasons = append(read.Reasons, string(k))
	}
	all := read.Plain && len(line.Commands) > 0
	for _, c := range line.Commands {
		if len(c.Words) == 0 {
			continue
		}
		text := tools.CommandRuleText(c)
		pr := pieceRead{Text: text, Status: "none"}
		words := make([]string, len(c.Words))
		for i, w := range c.Words {
			words[i] = w.Value
		}
		switch {
		case len(tools.DangerousFragments(c.Source())) > 0:
			pr.Status = "danger"
		case !allowable(words):
			pr.Status = "never"
		default:
			for _, mt := range matchers {
				if mt.re == nil {
					continue
				}
				if loc := mt.re.FindStringIndex(text); loc != nil {
					pr.Rule, pr.Status = mt.id, "match"
					pr.Start, pr.End = utf16Span(text, loc[0], loc[1])
					break
				}
			}
		}
		if pr.Status != "match" {
			all = false
		}
		read.Pieces = append(read.Pieces, pr)
	}
	if all && len(danger) == 0 {
		read.Result = "allow"
	}
	// A "this command" rule covers the line as it is, plain or not.
	if len(danger) == 0 {
		cmd := strings.TrimSpace(line.Source)
		for _, mt := range matchers {
			if mt.re == nil && mt.exact == cmd && mt.workdir == "" {
				read.Result = "allow"
				read.Pieces = []pieceRead{{Text: cmd, Rule: mt.id, Status: "match", End: len(utf16.Encode([]rune(cmd)))}}
				break
			}
		}
	}
	return read
}

// builtinFinds are the parts of a command a preset group's recognizer flags.
func builtinFinds(id, command string, req agent.GateRequest) []string {
	switch id {
	case "dangerous":
		return dangerList(req)
	case "ssh", "outbound":
		var ssh, other []string
		for _, f := range tools.OutboundFragments(command) {
			if s, _ := tools.OutboundKinds(f); s {
				ssh = append(ssh, f)
			} else {
				other = append(other, f)
			}
		}
		if id == "ssh" {
			return ssh
		}
		return other
	case "git_write":
		return tools.GitMetadataWrites(command)
	}
	return nil
}

// HTTP.

// handleRuleGroups: POST /api/apps/{aid}/assistant/approval-rules/groups
// makes a custom group ({name, effect}).
func (s *Server) handleRuleGroups(w http.ResponseWriter, r *http.Request) {
	agentID, owner, ok := s.rulesOwner(w, r)
	if !ok {
		return
	}
	var input struct {
		Name   string `json:"name"`
		Effect string `json:"effect"`
	}
	if err := decodeBody(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	group, err := s.mgr.createGroup(owner, agentID, input.Name, input.Effect)
	writeRuleResult(w, group, err)
}

// handleRuleGroup: PATCH renames or switches a group ({name?, enabled?}),
// DELETE deletes it, at /api/apps/{aid}/assistant/approval-rules/groups/{gid}.
func (s *Server) handleRuleGroup(w http.ResponseWriter, r *http.Request) {
	agentID, owner, ok := s.rulesOwner(w, r)
	if !ok {
		return
	}
	id := r.PathValue("gid")
	switch r.Method {
	case http.MethodPatch:
		var input struct {
			Name    *string `json:"name"`
			Enabled *bool   `json:"enabled"`
		}
		if err := decodeBody(r, &input); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		group, err := s.mgr.updateGroup(owner, agentID, id, input.Name, input.Enabled)
		if err == nil && input.Enabled != nil && group.Kind == GroupPreset {
			s.mgr.reconsiderAutoChecks(owner, agentID)
		}
		writeRuleResult(w, group, err)
	case http.MethodDelete:
		err := s.mgr.deleteGroup(owner, agentID, id)
		writeRuleResult(w, map[string]any{"deleted": true}, err)
	}
}

// handleGroupRules: POST /api/apps/{aid}/assistant/approval-rules/groups/{gid}/rules
// adds a regex rule to a group ({pattern, note}).
func (s *Server) handleGroupRules(w http.ResponseWriter, r *http.Request) {
	agentID, owner, ok := s.rulesOwner(w, r)
	if !ok {
		return
	}
	var input struct {
		Pattern string `json:"pattern"`
		Note    string `json:"note"`
	}
	if err := decodeBody(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rule, err := s.mgr.addGroupRule(owner, agentID, r.PathValue("gid"), input.Pattern, input.Note, "")
	writeRuleResult(w, rule, err)
}

// handleRulesTest: POST /api/apps/{aid}/assistant/approval-rules/test tries a
// command ({command, group?, pattern?}) and saves nothing.
func (s *Server) handleRulesTest(w http.ResponseWriter, r *http.Request) {
	agentID, owner, ok := s.rulesOwner(w, r)
	if !ok {
		return
	}
	var input struct {
		Command string `json:"command"`
		Group   string `json:"group"`
		Pattern string `json:"pattern"`
	}
	if err := decodeBody(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(input.Command) > maxRuleCommandBytes || len(input.Pattern) > 4*maxRulePatternBytes {
		writeErr(w, http.StatusBadRequest, errors.New("the command or the pattern is too long to try"))
		return
	}
	result, err := s.mgr.testRules(owner, agentID, input.Command, input.Group, input.Pattern)
	w.Header().Set("Cache-Control", "no-store")
	writeRuleResult(w, result, err)
}

// rulesOwner is the Agent and the account whose rules a request is about.
func (s *Server) rulesOwner(w http.ResponseWriter, r *http.Request) (agentID string, owner *identity.Scope, ok bool) {
	a, ok := s.studioApp(w, r)
	if !ok {
		return "", nil, false
	}
	owner = s.assistantOwner(r)
	if owner != nil && owner.IsRoom() {
		writeErr(w, http.StatusForbidden, errors.New("group conversations do not keep rules"))
		return "", nil, false
	}
	return a.ID, owner, true
}

// writeRuleResult answers a change to the rules: the value, or the refusal
// with a code the page puts in its own words.
func writeRuleResult(w http.ResponseWriter, value any, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, value)
		return
	}
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, errGroupNotFound), errors.Is(err, errRuleNotFound):
		status = http.StatusNotFound
	case errors.Is(err, errGroupLocked):
		status = http.StatusForbidden
	case errors.Is(err, errRuleTooMany), errors.Is(err, errGroupTooMany), errors.Is(err, errGroupRules):
		status = http.StatusConflict
	case !isRuleRefusal(err):
		status = http.StatusInternalServerError
	}
	if p := problemOf(err); p.Code != "" {
		writeJSON(w, status, map[string]any{"error": err.Error(), "code": p.Code, "detail": p.Detail, "expr": p.Expr})
		return
	}
	writeErr(w, status, err)
}

// isRuleRefusal reports an error that is the request's, not the server's.
func isRuleRefusal(err error) bool {
	if ruleErrorCode(err) != "" {
		return true
	}
	for _, e := range []error{errRuleKind, errRuleRegexKind, errRuleEffect, errGroupEffect, errRulePatternEmpty, errRulePatternLines} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
