package webservice

import (
	"context"
	"errors"
	"time"
)

// What the host knows of the runner's build results comes from the builds it
// followed to their end. Two things make that wrong: a result nobody told the
// host about (its own state was restored from an older backup, or a build was
// given up and the runner has since forgotten it), and one that is gone from
// the runner (its volume was removed by hand). Where the runner lists what it
// holds, the two are compared now and then.

const (
	// A result the host does not know is taken in once it is this old. A
	// younger one may belong to something that is still under way.
	strayResultAge = 24 * time.Hour
	// A list this long is not one the host can make sense of.
	resultPage  = 1000
	resultPages = 200
)

// reconcileLocked starts a round of comparing. The first one comes as soon as
// the platform is known to list its results.
func (m *Manager) reconcileLocked(now time.Time) {
	lister, ok := m.options.Runner.(ArtifactLister)
	if !ok || !m.view.Negotiated || !m.view.Has(FeatureArtifactList) || m.reconciling || now.Before(m.nextReconcile) {
		return
	}
	m.reconciling = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		began := m.now()
		held, err := listResults(m.ctx, lister)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.reconciling = false
		if m.ctx.Err() != nil {
			return
		}
		if err != nil {
			// Half a list says nothing about the results that are not on it.
			m.nextReconcile = m.now().Add(m.options.ArtifactInterval)
			return
		}
		m.nextReconcile = m.now().Add(m.options.ReconcileInterval)
		m.compareResultsLocked(held, began)
	}()
}

// listResults reads the whole list: for each owner the results it has, and
// when each was stored.
func listResults(ctx context.Context, lister ArtifactLister) (map[string]map[string]time.Time, error) {
	held := map[string]map[string]time.Time{}
	cursor := ""
	for pages := 0; pages < resultPages; pages++ {
		pageCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		page, next, err := lister.ListArtifacts(pageCtx, "", cursor, resultPage)
		cancel()
		if err != nil {
			return nil, err
		}
		for _, result := range page {
			if result.Owner == "" || !resultDigestForm.MatchString(result.Digest) {
				continue
			}
			if held[result.Owner] == nil {
				held[result.Owner] = map[string]time.Time{}
			}
			held[result.Owner][result.Digest] = result.CreatedAt
		}
		if next == "" {
			return held, nil
		}
		if next == cursor {
			break
		}
		cursor = next
	}
	return nil, errors.New("the list of build results has no end")
}

// compareResultsLocked takes in what the runner holds and the host does not
// know, and forgets what the host knows and the runner does not hold.
//
// Nothing is deleted here. A result that is taken in goes by the rule for all
// of them (see collectLocked): the host's own account may be what is missing,
// and the result then be the one a service runs.
func (m *Manager) compareResultsLocked(held map[string]map[string]time.Time, began time.Time) {
	// An account whose build is not over, or has an end the runner has not
	// told, is left for a later round: one of the results may be that build's.
	building := map[string]bool{}
	for _, run := range m.runs {
		if !run.Over() {
			building[run.Owner] = true
		}
	}
	for _, build := range m.disk.Abandoned {
		building[build.Owner] = true
	}
	type result struct{ owner, digest string }
	found, lost := []result{}, []result{}
	for owner, digests := range held {
		for digest, stored := range digests {
			if _, known := m.disk.Artifacts[owner][digest]; !known && !building[owner] && began.Sub(stored) >= strayResultAge {
				found = append(found, result{owner, digest})
			}
		}
	}
	for owner, digests := range m.disk.Artifacts {
		for digest, known := range digests {
			// What the host was told of since the list was begun need not be on it.
			if _, holds := held[owner][digest]; !holds && known.At.Before(began) {
				lost = append(lost, result{owner, digest})
			}
		}
	}
	if len(found) == 0 && len(lost) == 0 {
		return
	}
	now := m.now()
	_ = m.commitLocked(func(d *diskState) {
		if d.Artifacts == nil {
			d.Artifacts = map[string]map[string]knownArtifact{}
		}
		for _, r := range found {
			if d.Artifacts[r.owner] == nil {
				d.Artifacts[r.owner] = map[string]knownArtifact{}
			}
			d.Artifacts[r.owner][r.digest] = knownArtifact{At: now}
		}
		for _, r := range lost {
			delete(d.Artifacts[r.owner], r.digest)
			if len(d.Artifacts[r.owner]) == 0 {
				delete(d.Artifacts, r.owner)
			}
		}
	})
	m.nextCollect = time.Time{}
}
