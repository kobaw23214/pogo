package webunit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// An Agent asks its owner to do something to a service that only the owner
// does: make one, start, stop or restart it, put one of its versions into use,
// rename it, change its settings or give one of its secrets a value. The owner
// says yes or no on a card in the conversation; nothing is done before, and
// nothing at all where nobody would answer, unless the owner allowed it
// beforehand (Config.AgentRestart). A secret's value goes from the card into
// the store and nowhere else: the Agent learns that it was filled in. Where
// nobody can be asked it is kept for the owner instead (asked.go). Deleting a
// service and putting its data back are never asked for: they are done in the
// panel.

// Ask kinds.
const (
	AskCreate    = "create"
	AskStart     = "start"
	AskStop      = "stop"
	AskRestart   = "restart"
	AskActivate  = "activate"
	AskRename    = "rename"
	AskConfigure = "configure"
	AskSecret    = "secret"
)

// AskKinds are the kinds there are, the owner's management of a service
// (asks_manage.go) among them.
var AskKinds = append([]string{AskCreate, AskStart, AskStop, AskRestart, AskActivate, AskRename, AskConfigure, AskSecret}, manageKinds...)

// Ask is what an Agent asks its owner to do.
type Ask struct {
	Kind string
	// Unit is the service, for every kind but AskCreate.
	Unit string
	// Website, with AskCreate, is the conversation's website that is to be kept
	// as a service. Without one a service is made from the skeleton of Profile
	// in ProfileVersion, or the platform's default.
	Website        string
	Profile        string
	ProfileVersion string
	// Name is the new service's, with AskCreate, and the one a service is to
	// have, with AskRename.
	Name string
	// Version is the version AskActivate puts into use, by number, or by Label.
	Version int
	Label   string
	// What AskConfigure changes, as ConfigPatch has it.
	Env            map[string]*string
	Resources      map[string]*float64
	SwapWhenTested *bool
	// Secret is the name of the secret AskSecret has filled in.
	Secret string
	// Message is a line for the owner: why.
	Message string
	askManage
}

// Answers to an ask.
const (
	AnswerAccepted = "accepted"
	AnswerDeclined = "declined"
	// AnswerUndecided: the card went away without an answer (the run was
	// stopped, the conversation went into plan mode).
	AnswerUndecided = "undecided"
	// AnswerAllowed: the owner allowed it beforehand, and nobody was asked.
	AnswerAllowed = "allowed"
	// AnswerUnneeded: it is so already; nobody was asked and nothing was done.
	AnswerUnneeded = "unneeded"
	// AnswerPending: nobody could be asked, so it waits for the owner, who
	// was told (Confirming.Keep).
	AnswerPending = "pending"
)

// AskCard is what the owner is shown of an ask. Only the fields of its kind
// are set; none of them is a secret's value.
type AskCard struct {
	Kind    string `json:"kind"`
	Unit    string `json:"service_id,omitempty"`
	Name    string `json:"name"`
	Message string `json:"message,omitempty"`
	Session string `json:"session"`
	// How the service is now.
	State        string `json:"state,omitempty"`
	Running      bool   `json:"running,omitempty"`
	Current      int    `json:"current_version,omitempty"`
	CurrentLabel string `json:"current_version_label,omitempty"`
	// AskCreate: what it is made of, the Agent it is for (AgentName is filled
	// in by whoever shows the card) and how many the account has.
	Profile        string `json:"profile,omitempty"`
	ProfileVersion string `json:"profile_version,omitempty"`
	Website        string `json:"website_id,omitempty"`
	AgentName      string `json:"agent_name,omitempty"`
	Quota          *Quota `json:"quota,omitempty"`
	// AskActivate: the version, what it says of itself, how putting it into
	// use went last, and the files it changes against the one in use.
	Version      int        `json:"service_version,omitempty"`
	VersionLabel string     `json:"service_version_label,omitempty"`
	Note         string     `json:"note,omitempty"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	Outcome      string     `json:"outcome,omitempty"`
	Files        *Counts    `json:"files,omitempty"`
	Changes      []Changed  `json:"changes,omitempty"`
	// AskRename
	NewName string `json:"new_name,omitempty"`
	// AskConfigure: each setting that changes, before and after.
	Settings []AskChange `json:"settings,omitempty"`
	// Restarts: the service runs, and what is asked for restarts it.
	Restarts bool `json:"restarts,omitempty"`
	// AskSecret: its name, and whether it has a value that would be replaced,
	// stored when.
	Secret    string     `json:"secret,omitempty"`
	SecretSet bool       `json:"secret_set,omitempty"`
	SecretAt  *time.Time `json:"secret_updated_at,omitempty"`
	askCardManage
}

// AskChange is one setting an AskConfigure changes: a variable by its name,
// a resource or swap_when_tested. Before and After are what applies, nil for a
// variable that is not set; a resource that nobody sets gets its default,
// which the flags say.
type AskChange struct {
	Field         string `json:"field"`
	Name          string `json:"name,omitempty"`
	Before        any    `json:"before"`
	After         any    `json:"after"`
	BeforeDefault bool   `json:"before_default,omitempty"`
	AfterDefault  bool   `json:"after_default,omitempty"`
}

// Confirming is how an owner is asked, as the host provides it.
type Confirming struct {
	// Answered refuses where nobody would answer.
	Answered func() error
	// Confirm shows the card and waits for an answer. It ends without one when
	// the context does.
	Confirm func(context.Context, AskCard) (Answer, error)
	// Keep keeps an ask that nobody can be asked about (Answered refuses with
	// NobodyToAsk) for its owner, who is told, instead of refusing it.
	Keep bool
	// Place is what the conversation is called, for the owner to know it by.
	Place func() string
}

// Asked is what an ask came to.
type Asked struct {
	Kind   string
	Answer string
	// Reason is what the owner wrote with a refusal, or why nothing was needed.
	Reason string
	// Unit is the service as it is now; the new one, of an AskCreate that was
	// accepted.
	Unit Unit
	// Run is what puts a version into use, where something does.
	Run *webservice.BuildRun
	// Failure is why it was not done although it was accepted.
	Failure *webservice.Error
	// Restarted: the service is being started again with what was changed.
	Restarted bool
	// Secret is the secret that was asked for, as anyone may see it.
	Secret   *Secret
	Warnings []Problem
	// Repeated: the same operation was carried out before; nobody was asked.
	Repeated bool
	// Request is the request it waits as, with AnswerPending.
	Request string
	// What a management ask came to (asks_manage.go): the restore of a backup
	// under way, the service deleted, the accounts that edit it now, the
	// service on another Agent.
	Restore *webservice.DataRestore
	Deleted bool
	Editors []string
	Moved   bool
}

// askRunes is how long an ask's message may be.
const askRunes = 500

// CodeConfirmationUnavailable: nobody can be asked here, or what is asked
// cannot be asked now.
const CodeConfirmationUnavailable = "CONFIRMATION_UNAVAILABLE"

// NobodyToAsk is the refusal of a Confirming's or an Asking's Answered where
// nobody is there to ask at all, as against one that refuses for another
// reason: only after this one is a proposal kept for its owner (Asking.Keep).
func NobodyToAsk(message string) error {
	return failWith(CodeConfirmationUnavailable, message, map[string]any{"nobody": true})
}

// nobodyToAsk reports a refusal made by NobodyToAsk.
func nobodyToAsk(err error) bool {
	refused := asError(err)
	return refused != nil && refused.Code == CodeConfirmationUnavailable && refused.Details["nobody"] == true
}

// prepared is an ask that may be put to its owner: the card, and doing it.
type prepared struct {
	card     AskCard
	unit     Unit
	unneeded string // why nothing is to be done; nobody is asked then
	allowed  bool   // the owner allowed it beforehand; nobody is asked then
	do       func(ctx context.Context, asked time.Time) (Asked, error)
}

// AgentAsk asks the owner of a service, or of the Agent a new one is for, to
// do something to it, and does it when they say yes. Asked again under the
// same operation, an ask that was carried out is answered from what it did.
func (h *Host) AgentAsk(ctx context.Context, w Work, a Ask, c Confirming) (Asked, error) {
	if !slices.Contains(AskKinds, a.Kind) {
		return Asked{}, fail(CodeInvalidArgument, "unknown request "+clip(a.Kind, 32))
	}
	message, err := cleanNote(strings.Join(strings.Fields(a.Message), " "))
	if err != nil || utf8.RuneCountInString(message) > askRunes {
		return Asked{}, fail(CodeInvalidArgument, fmt.Sprintf("the message is one line for the owner, of at most %d characters", askRunes))
	}
	a.Message = message
	done, err := h.ordering(ctx, w)
	if err != nil {
		return Asked{}, err
	}
	defer done()
	digest := orderDigest("ask", a)
	prior, err := h.findAction(ctx, w.Owner, w.Session, w.Operation, digest)
	if err != nil {
		return Asked{}, err
	}
	if prior != nil {
		u, err := h.agentUnit(ctx, w, prior.unit)
		if err != nil {
			return Asked{}, err
		}
		return Asked{Kind: a.Kind, Answer: AnswerAccepted, Unit: u, Repeated: true}, nil
	}
	p, err := h.prepareAsk(ctx, w, a)
	if err != nil {
		return Asked{}, err
	}
	if p.unneeded != "" {
		return Asked{Kind: a.Kind, Answer: AnswerUnneeded, Reason: p.unneeded, Unit: p.unit}, nil
	}
	answer := AnswerAccepted
	asked := h.now()
	if p.allowed {
		answer = AnswerAllowed
	} else {
		if c.Answered == nil || c.Confirm == nil {
			err = NobodyToAsk("nobody can be asked here")
		} else {
			err = c.Answered()
		}
		if err != nil {
			switch {
			case nobodyToAsk(err) && c.Keep && keptKinds(a.Kind):
				place := ""
				if c.Place != nil {
					place = c.Place()
				}
				return h.keepAsk(ctx, w, a, p, place)
			case nobodyToAsk(err):
				err = failWith(CodeConfirmationUnavailable, "nobody is here to confirm this "+askWords[a.Kind]+", so nothing was done. Its owner can do it in the service's panel, or confirm it when they are in a conversation with you", map[string]any{"request": a.Kind})
			}
			return Asked{}, err
		}
		reply, err := c.Confirm(ctx, p.card)
		switch {
		case err != nil:
			return Asked{}, err
		case reply.Declined:
			return Asked{Kind: a.Kind, Answer: AnswerDeclined, Reason: asNote(reply.Reason), Unit: p.unit}, nil
		case !reply.Accepted:
			return Asked{Kind: a.Kind, Answer: AnswerUndecided, Unit: p.unit}, nil
		}
		// A new service the owner named otherwise on its card is made under
		// that name, checked as any other.
		if renamed := strings.TrimSpace(reply.Name); a.Kind == AskCreate && renamed != "" && renamed != p.card.Name {
			a.Name = renamed
			if p, err = h.prepareAsk(ctx, w, a); err != nil {
				return Asked{}, err
			}
		}
	}
	// It was said yes to: whether or not whoever asked waits for it any more.
	after := context.WithoutCancel(ctx)
	out, err := p.do(after, asked)
	if err != nil {
		var refused *webservice.Error
		if !errors.As(err, &refused) {
			return Asked{}, err
		}
		out.Failure = refused
	}
	out.Kind, out.Answer = a.Kind, answer
	if out.Unit.ID == "" {
		out.Unit = p.unit
	}
	// A deleted service has nothing left to record against (asks_manage.go
	// recorded it before deleting); asked again, it is not there.
	if out.Failure == nil && out.Unit.ID != "" && out.Answer != AnswerDeclined && !out.Deleted {
		if err = h.remember(after, w, out.Unit, action{digest: digest, unit: out.Unit.ID, ref: "ask:" + a.Kind}, "agent-"+a.Kind, w.Session); err != nil {
			return Asked{}, err
		}
	}
	if fresh, err := h.byID(after, out.Unit.ID); err == nil {
		out.Unit = fresh
	}
	// What starts the service, or a version of it, is a run to follow.
	starts := a.Kind == AskStart || a.Kind == AskRestart || out.Restarted
	if activation := out.Unit.Activation; out.Run == nil && out.Failure == nil && starts && activation != nil {
		out.Run = h.run(out.Unit, activation.Operation)
	}
	return out, nil
}

// askWords name the kinds in the words of a refusal.
var askWords = map[string]string{
	AskCreate: "new service", AskStart: "start", AskStop: "stop", AskRestart: "restart", AskActivate: "switch of versions",
	AskRename: "renaming", AskConfigure: "change of settings", AskSecret: "secret",
	AskRestore: "restore of data", AskDelete: "deletion", AskUnsetSecret: "removal of a secret", AskShare: "change of who edits it", AskMove: "move to another Agent",
}

// prepareAsk checks an ask and makes its card. What cannot be done is refused
// here, before anybody is asked.
func (h *Host) prepareAsk(ctx context.Context, w Work, a Ask) (prepared, error) {
	if a.Kind == AskCreate {
		return h.prepareCreate(ctx, w, a)
	}
	u, v, err := h.askedUnit(ctx, w, a.Unit, a.Kind)
	if err != nil {
		return prepared{}, err
	}
	by := w.By
	if by == "" {
		by = u.CreatedBy
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return prepared{}, err
	}
	p := prepared{unit: u, card: AskCard{Kind: a.Kind, Unit: u.ID, Name: u.Name, Message: a.Message, Session: w.Session, State: v.State, Running: v.Running, Current: u.Current, CurrentLabel: labels.Of(u.Current)}}
	owner, id := w.Owner, u.ID
	unitOnly := func(do func(context.Context) (Unit, error)) func(context.Context, time.Time) (Asked, error) {
		return func(ctx context.Context, _ time.Time) (Asked, error) {
			u, err := do(ctx)
			return Asked{Unit: u}, err
		}
	}
	switch a.Kind {
	case AskStart:
		if v.Running && v.State != "stopping" {
			p.unneeded = "it is running already; restart starts it again"
		}
		p.do = unitOnly(func(ctx context.Context) (Unit, error) { return h.Start(ctx, owner, id, by) })
	case AskStop:
		if !v.Running {
			p.unneeded = "it is not running"
		}
		p.do = unitOnly(func(ctx context.Context) (Unit, error) { return h.Stop(ctx, owner, id, by) })
	case AskRestart:
		p.allowed = u.Config.AgentRestart
		p.do = unitOnly(func(ctx context.Context) (Unit, error) { return h.Restart(ctx, owner, id, by) })
	case AskActivate:
		return h.prepareActivate(ctx, p, a, v, by)
	case AskRename:
		name, err := cleanName(a.Name)
		if err != nil {
			return prepared{}, err
		}
		if name == u.Name {
			p.unneeded = "it is called that already"
		}
		p.card.NewName = name
		p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
			_, err := h.SetConfig(ctx, owner, id, ConfigPatch{Name: &name, By: by})
			return Asked{}, err
		}
	case AskConfigure:
		return h.prepareConfigure(ctx, p, a, v, by)
	case AskSecret:
		return h.prepareSecret(ctx, p, a, v, by)
	case AskRestore, AskDelete, AskUnsetSecret, AskShare, AskMove:
		return h.prepareManage(ctx, w, p, a, v, by)
	}
	return p, nil
}

// askedUnit reads the service an ask is about: one of this account's on this
// Agent. One that is shared with the account to edit is its owner's to run.
func (h *Host) askedUnit(ctx context.Context, w Work, id, kind string) (Unit, View, error) {
	if id == "" {
		return Unit{}, View{}, fail(CodeInvalidArgument, "name the service with its service_id")
	}
	u, err := h.ownAgentUnit(ctx, w, id)
	if codeOf(err) == CodeNotFound {
		if refused := h.editorRefusal(ctx, w, id, askWords[kind]); refused != nil {
			return Unit{}, View{}, refused
		}
	}
	if err != nil {
		return Unit{}, View{}, err
	}
	v, err := h.view(ctx, u)
	return u, v, err
}

// prepareCreate asks for a new service: from a skeleton, or the conversation's
// website kept as one.
func (h *Host) prepareCreate(ctx context.Context, w Work, a Ask) (prepared, error) {
	if w.Agent == "" {
		return prepared{}, fail(CodeInvalidArgument, "a service is made for an Agent, and this conversation has none")
	}
	quota, err := h.Quota(ctx, w.Owner)
	if err != nil {
		return prepared{}, err
	}
	if quota.Current >= quota.Limit {
		return prepared{}, failWith(CodeQuotaExceeded, "the account has as many standing services as it may have; one of them has to be deleted in the panel first, or an administrator raises the limit", map[string]any{"scope": "services", "current": quota.Current, "limit": quota.Limit})
	}
	by := w.By
	if by == "" {
		by = w.Owner
	}
	p := prepared{card: AskCard{Kind: AskCreate, Message: a.Message, Session: w.Session, Quota: &quota}}
	view := h.services.Capabilities()
	if !view.Negotiated {
		return prepared{}, fail("FEATURE_UNAVAILABLE", "a standing service needs a runner and a gateway that both support Web services; this platform's have not both been upgraded")
	}
	if a.Website != "" {
		scope := webservice.Scope{Owner: w.Owner, Session: w.Session, Workspace: w.Workspace}
		raw, err := h.services.Execute(ctx, scope, webservice.Request{Action: "status", ServiceID: a.Website})
		if err != nil {
			return prepared{}, err
		}
		var r webservice.Record
		var public struct {
			Name string `json:"name"`
		}
		if err = errors.Join(json.Unmarshal(raw, &r), json.Unmarshal(raw, &public)); err != nil {
			return prepared{}, err
		}
		name := a.Name
		if name == "" {
			name = public.Name
		}
		if name, err = cleanName(name); err != nil {
			return prepared{}, err
		}
		p.card.Name, p.card.Website, p.card.Profile, p.card.ProfileVersion = name, a.Website, r.Spec.Profile, r.Spec.Version
		p.card.State, p.card.Running = r.State, r.State != "" && !slices.Contains(ended, r.State)
		order := KeepOrder{Scope: scope, ServiceID: a.Website, Agent: w.Agent, Name: name, By: by}
		p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
			kept, err := h.Keep(ctx, order)
			return Asked{Unit: kept.Unit, Warnings: kept.Warnings}, err
		}
		return p, nil
	}
	name, err := cleanName(a.Name)
	if err != nil {
		return prepared{}, err
	}
	profile, version := a.Profile, a.ProfileVersion
	if profile == "" {
		profile = webservice.DefaultProfile
	}
	if _, usable := view.Profile(profile, version); !usable {
		return prepared{}, profileUnavailable(view, profile, version)
	}
	if version == "" {
		version = draftVersion(view, profile, "")
	}
	if _, _, known := skeleton(profile, version, "service"); !known {
		return prepared{}, failWith(CodeProfileUnavailable, "there is no skeleton for "+profile+"; its owner can import a package in the panel instead", map[string]any{"available": view.Available()})
	}
	p.card.Name, p.card.Profile, p.card.ProfileVersion = name, profile, version
	order := New{Agent: w.Agent, Name: name, Profile: profile, Version: version, By: by}
	p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
		u, err := h.Create(ctx, w.Owner, order)
		return Asked{Unit: u}, err
	}
	return p, nil
}

// prepareActivate asks for a version to be put into use: an earlier one to go
// back to, or a later one.
func (h *Host) prepareActivate(ctx context.Context, p prepared, a Ask, v View, by string) (prepared, error) {
	u := p.unit
	if a.Version < 1 && a.Label == "" {
		return prepared{}, fail(CodeInvalidArgument, "activate needs service_version: a stored version, such as v26.11.30-rc.1")
	}
	target, err := h.findVersion(ctx, u, webservice.VersionRef{Number: a.Version, Label: a.Label})
	if err != nil {
		return prepared{}, err
	}
	if target.Number == u.wanted() && v.Running && u.Activation == nil {
		p.unneeded = target.Label + " is in use already"
	}
	created := target.CreatedAt
	p.card.Version, p.card.VersionLabel, p.card.Note, p.card.CreatedAt = target.Number, target.Label, target.Note, &created
	if o := target.Outcome; o != nil {
		p.card.Outcome = o.State
	}
	if u.Current > 0 && u.Current != target.Number {
		inUse, err := h.treeOf(ctx, u, u.Current)
		if err != nil && codeOf(err) != CodeNotFound {
			return prepared{}, err
		}
		if err == nil {
			next, err := h.tree(ctx, target)
			if err != nil {
				return prepared{}, err
			}
			changes := Compare(inUse, next)
			counts := countOf(changes)
			p.card.Files, p.card.Changes = &counts, []Changed{}
			for _, c := range changes[:min(len(changes), cardChanges)] {
				p.card.Changes = append(p.card.Changes, Changed{Path: c.Path, Status: c.Status})
			}
		}
	}
	owner, id, number := u.Owner, u.ID, target.Number
	p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
		u, err := h.Activate(ctx, owner, id, number, by)
		out := Asked{Unit: u}
		if a := u.Activation; err == nil && a != nil {
			out.Run = h.run(u, a.Operation)
		}
		return out, err
	}
	return p, nil
}

// prepareConfigure asks for settings to be changed. A change that could not be
// made is refused as the panel would refuse it; the card shows each setting
// that changes, as it is and as it would be.
func (h *Host) prepareConfigure(ctx context.Context, p prepared, a Ask, v View, by string) (prepared, error) {
	u := p.unit
	if len(a.Env) == 0 && len(a.Resources) == 0 && a.SwapWhenTested == nil {
		return prepared{}, fail(CodeInvalidArgument, "configure needs a setting to change: env, a resource or swap_when_tested")
	}
	patch := ConfigPatch{Env: a.Env, Resources: a.Resources, SwapWhenTested: a.SwapWhenTested, By: by}
	next, err := h.patched(ctx, u, patch)
	if err != nil {
		return prepared{}, err
	}
	m, err := h.currentManifest(ctx, u)
	if err != nil {
		return prepared{}, err
	}
	secrets := m.secretNames()
	before, after := map[string]Variable{}, map[string]Variable{}
	for _, variable := range h.variables(u, m, secrets) {
		before[variable.Name] = variable
	}
	for _, variable := range h.variables(next, m, secrets) {
		after[variable.Name] = variable
	}
	for _, name := range slices.Sorted(maps.Keys(a.Env)) {
		was, had := before[name]
		is, has := after[name]
		if had == has && was.Value == is.Value {
			continue
		}
		change := AskChange{Field: "env", Name: name}
		if had {
			change.Before = was.Value
		}
		if has {
			change.After = is.Value
		}
		p.card.Settings = append(p.card.Settings, change)
	}
	st, err := h.status(ctx, u)
	if err != nil {
		return prepared{}, err
	}
	now, then := h.resourcesOf(u, m, st), h.resourcesOf(next, m, st)
	for _, field := range []string{"cpus", "memory_mib", "pids", "start_timeout_seconds"} {
		if _, asked := a.Resources[field]; !asked {
			continue
		}
		was, is := resourceValue(now.Effective, field), resourceValue(then.Effective, field)
		wasOwn, isOwn := resourceValue(now.Own, field) != 0, resourceValue(then.Own, field) != 0
		if was == is && wasOwn == isOwn {
			continue
		}
		p.card.Settings = append(p.card.Settings, AskChange{Field: field, Before: was, After: is, BeforeDefault: !wasOwn, AfterDefault: !isOwn})
	}
	if a.SwapWhenTested != nil && *a.SwapWhenTested != u.Config.SwapWhenTested {
		p.card.Settings = append(p.card.Settings, AskChange{Field: "swap_when_tested", Before: u.Config.SwapWhenTested, After: *a.SwapWhenTested})
	}
	if len(p.card.Settings) == 0 {
		p.unneeded = "the settings are like that already"
	}
	restarts := v.Running && slices.ContainsFunc(p.card.Settings, func(c AskChange) bool { return c.Field != "swap_when_tested" })
	p.card.Restarts = restarts
	owner, id := u.Owner, u.ID
	p.do = func(ctx context.Context, _ time.Time) (Asked, error) {
		update, err := h.SetConfig(ctx, owner, id, patch)
		return Asked{Restarted: update.Restarted, Failure: update.Error}, err
	}
	return p, nil
}

// resourceValue is one of a service's resources by its field's name.
func resourceValue(r Resources, field string) float64 {
	switch field {
	case "cpus":
		return r.CPUs
	case "memory_mib":
		return float64(r.MemoryMiB)
	case "pids":
		return float64(r.Pids)
	case "start_timeout_seconds":
		return float64(r.StartTimeoutSeconds)
	}
	return 0
}

// prepareSecret asks for a secret to be filled in: one that the manifest of
// the version in use, or of the newest, declares. Its value is written on the
// card, which the owner's page stores as any other secret; what is checked
// here once they said yes is that it was.
func (h *Host) prepareSecret(ctx context.Context, p prepared, a Ask, v View, by string) (prepared, error) {
	u := p.unit
	name := a.Secret
	if !envName.MatchString(name) || reservedEnv(name) {
		return prepared{}, fail(CodeInvalidArgument, "secret must name a secret as pogo-web.json declares it: letters, digits and underscores, not one the platform sets")
	}
	declared := false
	for _, number := range []int{u.Current, u.Last} {
		if number == 0 {
			continue
		}
		version, err := h.version(ctx, u.ID, number)
		if err != nil {
			return prepared{}, err
		}
		declared = declared || slices.Contains(version.Manifest.secretNames(), name)
		if slices.Contains(h.portNames(version.Manifest), name) {
			return prepared{}, fail(CodeInvalidArgument, name+" is set by the platform and cannot be a secret")
		}
	}
	if !declared {
		return prepared{}, failWith("SECRET_NOT_DECLARED", fmt.Sprintf("pogo-web.json of “%s” does not declare %s: checkout, add {\"name\":\"%s\",\"secret\":true} to env and propose that version, then ask for the secret", u.Name, name, name), map[string]any{"secret": name})
	}
	if _, plain := u.Config.Env[name]; plain {
		return prepared{}, failWith(CodeInvalidArgument, name+" is a plain variable of this service; its owner has to take that away in the panel first", map[string]any{"name": name})
	}
	secrets, err := h.secrets(ctx, u)
	if err != nil {
		return prepared{}, err
	}
	for _, secret := range secrets {
		if secret.Name == name && !secret.Lost && secret.Set {
			at := secret.UpdatedAt
			p.card.SecretSet, p.card.SecretAt = true, &at
		}
	}
	p.card.Secret, p.card.Restarts = name, v.Running
	restart := v.Running
	owner, id := u.Owner, u.ID
	p.do = func(ctx context.Context, asked time.Time) (Asked, error) {
		out := Asked{Secret: &Secret{Name: name}}
		secrets, err := h.secrets(ctx, u)
		if err != nil {
			return out, err
		}
		for _, secret := range secrets {
			if secret.Name == name && !secret.Lost && !secret.UpdatedAt.Before(asked.UTC().Truncate(time.Millisecond)) {
				out.Secret = &Secret{Name: name, Set: true, Declared: true, UpdatedAt: secret.UpdatedAt}
			}
		}
		if !out.Secret.Set {
			return out, fail("SECRET_NOT_FILLED", "the owner said yes, and no value was stored; nothing changed")
		}
		if restart {
			_, err = h.Restart(ctx, owner, id, by)
			out.Restarted = err == nil
		}
		return out, err
	}
	return p, nil
}

// ---- proposals nobody was asked about ----

// NoticeProposed is the kind of notice an owner gets of a version an Agent
// proposed while nobody could be asked: it waits for them in the panel.
const NoticeProposed = "proposed"

// tellProposed tells the owner of a version that waits for them.
func (h *Host) tellProposed(u Unit, r Request) {
	notice := Notice{ID: "request-" + r.ID, Unit: u.ID, Name: u.Name, Agent: u.Agent, Kind: NoticeProposed, Version: r.Version, At: r.CreatedAt}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tellLocked(Event{Unit: u.ID, Owner: u.Owner, Agent: u.Agent, Notice: &notice})
}
