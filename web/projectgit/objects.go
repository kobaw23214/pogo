package projectgit

import (
	"bufio"
	"compress/zlib"
	"errors"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// Read an object with a bound on the decompressed bytes, including when the
// header is malformed. Verify its ID before showing or building on its data.
func (r *repo) object(kind plumbing.ObjectType, hash plumbing.Hash, limit int64) (*plumbing.MemoryObject, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	hex := hash.String()
	f, err := (readFS{r.meta, r.ctx}).Open("objects/" + hex[:2] + "/" + hex[2:])
	var reader io.Reader
	var size int64
	switch {
	case err == nil:
		defer f.Close()
		z, err := zlib.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer z.Close()
		br := bufio.NewReaderSize(z, 128)
		header, err := br.ReadSlice(0)
		if err != nil {
			return nil, ErrUnsupported
		}
		typeName, sizeText, ok := strings.Cut(string(header[:len(header)-1]), " ")
		if !ok || typeName != kind.String() {
			return nil, ErrUnsupported
		}
		size, err = strconv.ParseInt(sizeText, 10, 64)
		if err != nil {
			return nil, ErrUnsupported
		}
		reader = br
	case errors.Is(err, fs.ErrNotExist):
		return r.packedObject(kind, hash, limit)
	default:
		return nil, err
	}
	if size < 0 || size > limit {
		return nil, ErrTooLarge
	}
	mem := &plumbing.MemoryObject{}
	mem.SetType(kind)
	n, err := io.Copy(mem, io.LimitReader(reader, size+1))
	if err != nil {
		return nil, err
	}
	if n != size || mem.Hash() != hash {
		return nil, ErrUnsupported
	}
	return mem, nil
}
func (r *repo) commitObject(h plumbing.Hash) (*object.Commit, error) {
	mem, err := r.object(plumbing.CommitObject, h, 1<<20)
	if err != nil {
		return nil, err
	}
	c := &object.Commit{}
	return c, c.Decode(mem)
}
