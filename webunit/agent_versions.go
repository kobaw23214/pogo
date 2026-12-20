package webunit

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yosukeno/pogo/webservice"
)

// What an Agent reads of a service's stored versions: the list, newest first,
// and what changed from one version to another. As everywhere an Agent reads
// versions, they are named by their labels (label.go), never by their numbers.

// agentVersionsListed is how many versions an Agent is shown: the newest.
const agentVersionsListed = 20

// AgentVersionsKept is what an Agent is told of what is kept of versions.
const AgentVersionsKept = "kept: files = whole: it can be activated, compared (diff), checked out and exported; record = only what it was, so none of that. with_files lists all that are whole."

// AgentVersion is a stored version as an Agent reads it.
type AgentVersion struct {
	Version string `json:"service_version"`
	// Kept is what is kept of it: KeepsFiles or KeepsRecord (records.go).
	Kept      string    `json:"kept"`
	Base      string    `json:"based_on,omitempty"`
	Source    string    `json:"source,omitempty"`
	Note      string    `json:"note,omitempty"`
	InUse     bool      `json:"in_use,omitempty"`
	Added     int       `json:"added"`
	Modified  int       `json:"modified"`
	Deleted   int       `json:"deleted"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
	// Outcome is how putting it into use last went: ready, failed or rolled-back.
	Outcome string `json:"outcome,omitempty"`
}

// AgentVersions lists a service's newest versions, whole or a record, newest
// first; says which versions are whole, all of them; and how many versions it
// was given in all, those dropped before records were kept with them.
func (h *Host) AgentVersions(ctx context.Context, w Work, unit string) (Unit, []AgentVersion, []string, int, error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return Unit{}, nil, nil, 0, err
	}
	history, err := h.history(ctx, u)
	if err != nil {
		return Unit{}, nil, nil, 0, err
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return Unit{}, nil, nil, 0, err
	}
	out, whole := []AgentVersion{}, []string{}
	for _, e := range history {
		if e.Keeps == KeepsFiles {
			whole = append(whole, e.Label)
		}
	}
	for _, e := range withRecords(history, agentVersionsListed) {
		var row AgentVersion
		var outcome *Outcome
		if v := e.Version; v != nil {
			row = AgentVersion{Base: labels.Of(v.Base), Source: v.Source, Note: v.Note, InUse: v.Number == u.Current,
				Added: v.Added, Modified: v.Modified, Deleted: v.Deleted, CreatedAt: v.CreatedAt, CreatedBy: v.CreatedBy}
			outcome = v.Outcome
		} else {
			r := e.Record
			row = AgentVersion{Base: labels.Of(r.Base), Source: r.Source, Note: r.Note,
				Added: r.Added, Modified: r.Modified, Deleted: r.Deleted, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy}
			outcome = r.Outcome
		}
		row.Version, row.Kept = e.Label, e.Keeps
		if outcome != nil {
			row.Outcome = outcome.State
		}
		out = append(out, row)
	}
	return u, out, whole, len(history), nil
}

// AgentDiff compares two versions of a service: version, the newest where it
// names none, and base, the one version was made from where it names none.
func (h *Host) AgentDiff(ctx context.Context, w Work, unit string, version, base webservice.VersionRef) (Unit, Difference, error) {
	u, err := h.agentUnit(ctx, w, unit)
	if err != nil {
		return Unit{}, Difference{}, err
	}
	number := u.Last
	if !version.IsZero() {
		v, err := h.findVersion(ctx, u, version)
		if err != nil {
			return Unit{}, Difference{}, err
		}
		number = v.Number
	}
	from := 0
	if !base.IsZero() {
		v, err := h.findVersion(ctx, u, base)
		if err != nil {
			return Unit{}, Difference{}, err
		}
		from = v.Number
	}
	d, err := h.Diff(ctx, u.Owner, u.ID, number, from, "")
	if code := codeOf(err); base.IsZero() && (code == CodeNotFound || code == CodeVersionRecordOnly) {
		// The version is there (the newest, or found above): what is not is
		// the one it was made from, no longer kept. The oldest version kept
		// is often so.
		return Unit{}, Difference{}, h.baseNotKept(ctx, u, number)
	}
	return u, d, err
}

// baseNotKept refuses a comparison with the version another was made from,
// which is no longer kept whole, by its label (labels outlive their versions),
// with the labels of those that are.
func (h *Host) baseNotKept(ctx context.Context, u Unit, number int) error {
	v, err := h.version(ctx, u.ID, number)
	if err != nil {
		return err
	}
	labels, err := h.labels(ctx, u.ID)
	if err != nil {
		return err
	}
	// As Diff takes it: the one it was made from, or the one before it.
	base := v.Base
	if base == 0 {
		base = number - 1
	}
	kept := []string{}
	if versions, err := h.versions(ctx, u.ID); err == nil {
		for _, v := range versions {
			kept = append(kept, v.Label)
		}
	}
	if _, err = h.recordOf(ctx, u.ID, base); err == nil {
		return failWith(CodeVersionRecordOnly, fmt.Sprintf("“%s” keeps only the record of %s, the version %s was made from, not its files: name base_version, one of %s", u.Name, labels.Of(base), v.Label, strings.Join(kept, ", ")),
			map[string]any{"version": base, "version_label": labels.Of(base), "kept": KeepsRecord, "versions": kept})
	}
	return failWith(CodeNotFound, fmt.Sprintf("“%s” no longer keeps %s, the version %s was made from: name base_version, one of %s", u.Name, labels.Of(base), v.Label, strings.Join(kept, ", ")), map[string]any{"versions": kept})
}
