package projectgit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"

	"github.com/go-git/go-git/v5/plumbing/format/index"
)

// go-git deliberately omits optional extensions/CE_VALID during encoding.
// Only rebuild an ordinary index or discard regenerable caches. Reading and
// staged-only commits can still use an index whose metadata we cannot rewrite.
func (r *repo) readIndex() (*index.Index, bool, error) {
	idx := &index.Index{Version: 2}
	f, err := (readFS{r.meta, r.ctx}).Open("index")
	if errors.Is(err, fs.ErrNotExist) {
		return idx, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > limit {
		return nil, false, ErrTooLarge
	}
	if len(data) < 32 || !bytes.Equal(data[:4], []byte("DIRC")) {
		return nil, false, ErrUnsupported
	}
	n := binary.BigEndian.Uint32(data[8:12])
	if n > maxEntries {
		return nil, false, ErrTooLarge
	}
	if err := index.NewDecoder(bytes.NewReader(data)).Decode(idx); err != nil {
		return nil, false, err
	}
	rest := data[12 : len(data)-20]
	writable := true
	for range n {
		if len(rest) < 62 {
			return nil, false, ErrUnsupported
		}
		flags := binary.BigEndian.Uint16(rest[60:62])
		if flags&0x8000 != 0 {
			writable = false
		} // assume-unchanged
		header := 62
		if flags&0x4000 != 0 {
			header += 2
		}
		if header >= len(rest) {
			return nil, false, ErrUnsupported
		}
		// V4 precedes the common-prefix-compressed name with a variable
		// width strip length; its final byte can itself be NUL.
		start := header
		if idx.Version == 4 {
			for start < len(rest) && rest[start]&0x80 != 0 {
				start++
			}
			start++
			if start >= len(rest) {
				return nil, false, ErrUnsupported
			}
		}
		end := bytes.IndexByte(rest[start:], 0)
		if end < 0 {
			return nil, false, ErrUnsupported
		}
		length := start + end + 1
		if idx.Version != 4 {
			length = (length + 7) &^ 7
		}
		if length > len(rest) {
			return nil, false, ErrUnsupported
		}
		rest = rest[length:]
	}
	for len(rest) > 0 {
		if len(rest) < 8 {
			return nil, false, ErrUnsupported
		}
		length := int64(binary.BigEndian.Uint32(rest[4:8]))
		if length > int64(len(rest)-8) {
			return nil, false, ErrUnsupported
		}
		switch string(rest[:4]) {
		case "TREE", "EOIE", "IEOT", "UNTR", "FSMN":
		default:
			writable = false
		}
		rest = rest[8+length:]
	}
	return idx, writable, nil
}
