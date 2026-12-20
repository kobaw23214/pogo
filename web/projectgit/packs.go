package projectgit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/idxfile"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
)

type packIndex struct {
	name string
	idx  *idxfile.MemoryIndex
}

// Bound the total indexes and reconstruct only the requested object's chain.
// This avoids a small, user-controlled pack asking for an unbounded delta
// expansion or a cycle, even when the final object is small.
func (r *repo) packedObject(kind plumbing.ObjectType, hash plumbing.Hash, limit int64) (*plumbing.MemoryObject, error) {
	fsys := readFS{r.meta, r.ctx}
	const packDir = "objects/pack/"
	if r.packs == nil {
		r.packs = []packIndex{}
		items, err := fsys.ReadDir("objects/pack")
		if errors.Is(err, fs.ErrNotExist) {
			return nil, plumbing.ErrObjectNotFound
		}
		if err != nil {
			return nil, err
		}
		var total int64
		for _, item := range items {
			name := item.Name()
			if !strings.HasSuffix(name, ".idx") {
				continue
			}
			id := strings.TrimSuffix(strings.TrimPrefix(name, "pack-"), ".idx")
			if !plumbing.IsHash(id) || name != "pack-"+id+".idx" || !item.Mode().IsRegular() {
				return nil, ErrUnsupported
			}
			total += item.Size()
			if total > 16<<20 || len(r.packs) >= 64 {
				return nil, ErrTooLarge
			}
			f, err := fsys.Open(packDir + name)
			if err != nil {
				return nil, err
			}
			idx := idxfile.NewMemoryIndex()
			err = idxfile.NewDecoder(f).Decode(idx)
			f.Close()
			if err != nil {
				return nil, err
			}
			if plumbing.Hash(idx.PackfileChecksum) != plumbing.NewHash(id) {
				return nil, ErrUnsupported
			}
			r.packs = append(r.packs, packIndex{packDir + "pack-" + id + ".pack", idx})
		}
	}
	for _, p := range r.packs {
		offset, err := p.idx.FindOffset(hash)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		f, err := fsys.Open(p.name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		sc := packfile.NewScanner(f)
		if _, _, err := sc.Header(); err != nil {
			return nil, err
		}
		data, err := p.expand(sc, offset, kind, limit)
		if err != nil {
			return nil, err
		}
		mem := &plumbing.MemoryObject{}
		mem.SetType(kind)
		mem.Write(data)
		if mem.Hash() != hash {
			return nil, ErrUnsupported
		}
		return mem, nil
	}
	return nil, plumbing.ErrObjectNotFound
}

func (p packIndex) expand(sc *packfile.Scanner, offset int64, kind plumbing.ObjectType, limit int64) ([]byte, error) {
	var deltas [][]byte
	var result []byte
	seen := map[int64]bool{}
	var budget int64 = 64 << 20
	for {
		if seen[offset] || offset < 12 || len(seen) >= 128 {
			return nil, ErrUnsupported
		}
		seen[offset] = true
		h, err := sc.SeekObjectHeader(offset)
		if err != nil {
			return nil, err
		}
		if h.Length < 0 || h.Length > maxBlob || h.Length > budget {
			return nil, ErrTooLarge
		}
		budget -= h.Length
		reader, err := sc.ReadObject()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(reader, h.Length+1))
		reader.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(data)) != h.Length {
			return nil, ErrUnsupported
		}
		if h.Type == kind {
			result = data
			break
		}
		switch h.Type {
		case plumbing.OFSDeltaObject:
			offset = h.OffsetReference
		case plumbing.REFDeltaObject:
			offset, err = p.idx.FindOffset(h.Reference)
			if err != nil {
				return nil, err
			}
		default:
			return nil, ErrUnsupported
		}
		deltas = append(deltas, data)
	}
	for i := len(deltas) - 1; i >= 0; i-- {
		br := bytes.NewReader(deltas[i])
		baseSize, err := binary.ReadUvarint(br)
		if err != nil || baseSize != uint64(len(result)) {
			return nil, ErrUnsupported
		}
		n, err := binary.ReadUvarint(br)
		if err != nil || n > maxBlob || n > uint64(budget) {
			return nil, ErrTooLarge
		}
		budget -= int64(n)
		result, err = packfile.PatchDelta(result, deltas[i])
		if err != nil {
			return nil, err
		}
	}
	if int64(len(result)) > limit {
		return nil, ErrTooLarge
	}
	return result, nil
}
