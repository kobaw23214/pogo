package webservice

import (
	"context"
	"io"
	"sync"
	"time"
)

// What a service's owner takes out of the platform: the files of a build result.

// reachableLocked is a service that a scope may have something done with.
func (m *Manager) reachableLocked(scope Scope, id string) (Record, error) {
	if m.closed {
		return Record{}, Fail("FEATURE_DISABLED", "service manager is closed")
	}
	if m.fencedLocked(scope) {
		return Record{}, Fail("NOT_FOUND", "service not found")
	}
	r, err := m.ownedLocked(scope, id)
	if err != nil {
		return Record{}, err
	}
	if m.disk.DeletingServices[id] {
		return Record{}, deletionPending()
	}
	return r, nil
}

// readingLocked counts those who read a result. One that is read is not deleted
// from the runner.
func (m *Manager) readingLocked(owner, digest string, change int) {
	if m.reading == nil {
		m.reading = map[string]map[string]int{}
	}
	if m.reading[owner] == nil {
		m.reading[owner] = map[string]int{}
	}
	if m.reading[owner][digest] += change; m.reading[owner][digest] <= 0 {
		delete(m.reading[owner], digest)
	}
	if len(m.reading[owner]) == 0 {
		delete(m.reading, owner)
	}
}

// resultsOfLocked are the results that are a service's own: what it runs, its
// releases, what is held for it and what its builds made.
func (m *Manager) resultsOfLocked(r Record) map[string]bool {
	results := map[string]bool{}
	if r.Artifact != nil {
		results[r.Artifact.Digest] = true
	}
	for _, release := range m.disk.Releases[r.ServiceID] {
		results[release.Artifact.Digest] = true
	}
	for _, digest := range m.disk.Held[r.ServiceID] {
		results[digest] = true
	}
	for _, run := range m.runs {
		if run.ServiceID == r.ServiceID && run.Result != nil {
			results[run.Result.Digest] = true
		}
	}
	return results
}

// ReadResult streams a build result that the runner keeps for a service: a tar
// of directories and regular files, in the order of their paths. Another
// service's result is none of it, also where both are the same account's. The
// result stays on the runner until what is returned was closed or ctx is done.
// It ends without an error only when all of the result was read, and was found
// to be what the digest says.
func (m *Manager) ReadResult(ctx context.Context, scope Scope, serviceID, digest string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, err := checkScope(scope)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	r, err := m.reachableLocked(scope, serviceID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	reader, reads := m.options.Runner.(ArtifactReader)
	if !reads || !m.view.Negotiated || !m.view.Has(FeatureArtifactContent) {
		m.mu.Unlock()
		return nil, &Error{Code: "FEATURE_UNAVAILABLE", Message: "this platform's runner cannot hand out the files of a build result"}
	}
	// One that the collector is deleting at this moment cannot be taken back.
	_, known := m.disk.Artifacts[r.Owner][digest]
	if !known || !m.resultsOfLocked(r)[digest] || m.collecting[r.Owner] && !m.referencedLocked()[r.Owner][digest] {
		m.mu.Unlock()
		return nil, &Error{Code: CodeArtifactInvalid, Message: "this build result is no longer kept on the runner; build the version again"}
	}
	m.readingLocked(r.Owner, digest, 1)
	m.mu.Unlock()
	release := sync.OnceFunc(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.readingLocked(r.Owner, digest, -1)
		m.nextCollect = time.Time{}
	})
	content, err := reader.ReadArtifact(ctx, r.Owner, digest)
	if err != nil {
		release()
		return nil, err
	}
	stop := context.AfterFunc(ctx, release)
	return &heldReader{ReadCloser: content, release: func() { stop(); release() }}, nil
}

// heldReader lets go of what it reads from when it is closed.
type heldReader struct {
	io.ReadCloser
	release func()
}

func (h *heldReader) Close() error {
	defer h.release()
	return h.ReadCloser.Close()
}
