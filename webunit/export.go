package webunit

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// Package.Kind values.
const (
	KindSource   = "source"
	KindDelivery = "delivery"
)

// Package is a version that is about to leave as a file. Nothing in it is a
// secret's value: a package that would hold one is refused.
type Package struct {
	FileName string
	Unit     Unit
	Version  Version
	// Bytes is what it unpacks to.
	Bytes int64

	store  *Store
	tree   Tree
	prefix string            // what its paths begin with in the package
	docs   map[string][]byte // what the version itself does not have

	// Of a delivery package: what was built, and how that is read once more.
	artifacts Tree
	read      func(context.Context) (io.ReadCloser, error)

	release func() // lets go of the version, which is whole until then (records.go)
}

// Close lets go of the version a package is of: one that nothing else needs
// whole may keep only its record from then on. WriteTo closes it as well.
func (p *Package) Close() {
	if p.release != nil {
		p.release()
	}
}

// Export prepares a version as a source package. number is the version, zero
// the one in use.
func (s *Store) Export(ctx context.Context, owner, id, kind string, number int, by string) (*Package, error) {
	u, err := s.unit(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	switch kind {
	case KindSource:
	default:
		return nil, fail(CodeInvalidArgument, "kind must be source or delivery")
	}
	release, err := s.pin(ctx, u.ID, u.sourceNumber(number))
	if err != nil {
		return nil, err
	}
	done := false
	defer func() {
		if !done {
			release()
		}
	}()
	v, tree, err := s.source(ctx, u, number)
	if err != nil {
		return nil, err
	}
	for _, f := range tree {
		if !s.objects.has(f.Hash, f.Size) {
			return nil, damaged(f, nil)
		}
	}
	if err = s.searchSecrets(ctx, u, tree, nil); err != nil {
		return nil, err
	}
	label, err := s.label(ctx, u.ID, v.Number)
	if err != nil {
		return nil, err
	}
	origin, err := json.MarshalIndent(Origin{Schema: 1, Unit: u.ID, Name: u.Name, Version: v.Number, Label: label, ExportedAt: s.now().UTC().Truncate(time.Second), Digest: "sha256:" + v.Digest}, "", "  ")
	if err != nil {
		return nil, err
	}
	p := &Package{Unit: u, Version: v, store: s, tree: tree, docs: v.generated(tree, u.Slot), release: release}
	p.docs[OriginFile] = append(origin, '\n')
	// Named after what the version is called: v26.11.30-rc.2, not its place in the list.
	p.FileName = fmt.Sprintf("%s-%s-source.zip", u.Slot, label)
	p.Bytes = tree.Bytes()
	for _, data := range p.docs {
		p.Bytes += int64(len(data))
	}
	if err = s.record(ctx, u.Owner, u.ID, by, "export", fmt.Sprintf("%d %s", v.Number, kind)); err != nil {
		return nil, err
	}
	done = true
	return p, nil
}

// sourceNumber is the version that is meant: the numbered one, or with zero
// the one in use, or the newest if none is.
func (u Unit) sourceNumber(number int) int {
	if number != 0 {
		return number
	}
	if u.Current != 0 {
		return u.Current
	}
	return u.Last
}

// source is a version's files: the numbered one, or with zero the one in use,
// or the newest if none is.
func (s *Store) source(ctx context.Context, u Unit, number int) (Version, Tree, error) {
	if number = u.sourceNumber(number); number == 0 {
		return Version{}, nil, fail(CodeNoSource, "no source of this service is stored")
	}
	v, err := s.whole(ctx, u, number)
	if err != nil {
		return Version{}, nil, err
	}
	tree, err := s.tree(ctx, v)
	return v, tree, err
}

// WriteTo writes the package. An error after the first byte leaves a file that
// does not open: the list of a zip is at its end.
func (p *Package) WriteTo(ctx context.Context, w io.Writer) error {
	defer p.Close()
	out := zip.NewWriter(w)
	names := make([]string, 0, len(p.tree)+len(p.docs))
	for _, f := range p.tree {
		names = append(names, p.prefix+f.Path)
	}
	for name := range p.docs {
		names = append(names, name)
	}
	fixed := []string{ManifestFile, ReadmeFile, EnvExampleFile, OriginFile, deliveryManifest, deliveryDocker, deliverySums}
	sort.Slice(names, func(i, j int) bool {
		a, b := slices.Index(fixed, names[i]), slices.Index(fixed, names[j])
		switch {
		case a >= 0 && b >= 0:
			return a < b
		case a >= 0 || b >= 0:
			return a >= 0
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		data, generated := p.docs[name]
		f, _ := p.tree.Find(strings.TrimPrefix(name, p.prefix))
		if generated {
			f = File{Time: p.Version.CreatedAt.Truncate(time.Second)}
		}
		entry, err := out.CreateHeader(zipHeader(name, f))
		if err != nil {
			return err
		}
		if generated {
			_, err = io.Copy(entry, bytes.NewReader(data))
		} else {
			err = p.store.objects.copyTo(ctx, entry, f)
		}
		if err != nil {
			return err
		}
	}
	if p.read != nil {
		if err := p.writeArtifacts(ctx, out); err != nil {
			return err
		}
	}
	return out.Close()
}

// A value shorter than this is too likely to be in source by chance: refusing
// to export over it would help nobody.
const searchedSecretBytes = 12

// searched are the values of a unit's secrets that are searched for, with the
// secrets' names.
func (s *Store) searched(ctx context.Context, u Unit) (needles [][]byte, names []string, err error) {
	secrets, err := s.secrets(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	for _, secret := range secrets {
		// One whose key is lost cannot be read, by anyone.
		if secret.Lost {
			continue
		}
		values, err := s.values(ctx, u.Owner, u.ID, []string{secret.Name})
		if err != nil {
			return nil, nil, keyError(err)
		}
		if value := strings.TrimSpace(values[secret.Name]); len(value) >= searchedSecretBytes {
			needles, names = append(needles, []byte(value)), append(names, secret.Name)
		}
	}
	return needles, names, nil
}

// searchText refuses a text, of what it says, for the same reason.
func (s *Store) searchText(ctx context.Context, u Unit, what, text string) error {
	needles, names, err := s.searched(ctx, u)
	if err != nil {
		return err
	}
	for i, needle := range needles {
		if strings.Contains(text, string(needle)) {
			return failWith(CodeSecretInSource, "the value of a secret ("+names[i]+") is written into "+what+"; take it out first", map[string]any{"files": []string{}, "secrets": []string{names[i]}})
		}
	}
	return nil
}

// searchSecrets refuses source that has the value of one of the unit's secrets
// written into it. It names the files and the secrets, never a value. from has
// the files that are not in the store yet.
func (s *Store) searchSecrets(ctx context.Context, u Unit, tree Tree, from *staged) error {
	needles, names, err := s.searched(ctx, u)
	if err != nil || len(needles) == 0 {
		return err
	}
	found := map[string]bool{}
	files := []string{}
	for _, f := range tree {
		hits, err := s.search(ctx, f, from, needles)
		if err != nil {
			return err
		}
		if len(hits) > 0 && len(files) < maxProblems {
			files = append(files, f.Path)
		}
		for _, i := range hits {
			found[names[i]] = true
		}
	}
	if len(files) == 0 {
		return nil
	}
	named := make([]string, 0, len(found))
	for name := range found {
		named = append(named, name)
	}
	sort.Strings(named)
	return failWith(CodeSecretInSource, "the value of a secret ("+strings.Join(named, ", ")+") is written into the source, in "+strings.Join(files[:min(len(files), 3)], ", ")+"; take it out first", map[string]any{"files": files, "secrets": named})
}

// search lists which needles a file holds.
func (s *Store) search(ctx context.Context, f File, from *staged, needles [][]byte) ([]int, error) {
	var r io.ReadCloser
	var err error
	if from != nil && from.holds(f.Hash) {
		r, err = os.Open(from.path(f.Hash))
	} else {
		r, err = s.objects.open(f)
	}
	if err != nil {
		return nil, err
	}
	defer r.Close()
	overlap := 0
	for _, needle := range needles {
		overlap = max(overlap, len(needle)-1)
	}
	hit := make([]bool, len(needles))
	buffer := make([]byte, 0, 1<<20+overlap)
	for {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		n, err := io.ReadFull(r, buffer[len(buffer):cap(buffer)])
		buffer = buffer[:len(buffer)+n]
		for i, needle := range needles {
			hit[i] = hit[i] || bytes.Contains(buffer, needle)
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return nil, err
		}
		keep := min(overlap, len(buffer))
		copy(buffer, buffer[len(buffer)-keep:])
		buffer = buffer[:keep]
	}
	hits := []int{}
	for i, h := range hit {
		if h {
			hits = append(hits, i)
		}
	}
	return hits, nil
}
