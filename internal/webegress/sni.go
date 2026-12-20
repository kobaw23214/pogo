package webegress

import (
	"encoding/binary"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"time"
)

const (
	// A ClientHello is read up to this size, and for this long once it has
	// begun: one that is larger, or slower, is not read.
	maxHello  = 64 << 10
	helloWait = 5 * time.Second
	// What is read first, before it is known to be TLS.
	firstRead = 2 << 10
	// The most that is read for a ClientHello: the largest, with the headers
	// of the records it comes in.
	maxHelloRead = maxHello + 1<<10
	// What a ClientHello takes beyond a small one is taken from what all
	// connections share (Gateway.helloRoom), for what is read and for the
	// handshake put together from it: a service could otherwise have every
	// connection it may open hold the most.
	smallHello  = 16 << 10
	largeHellos = 16 << 20
)

// hello is what a client sent first, as far as TLS goes.
type hello struct {
	tls  bool   // it began a TLS handshake record
	done bool   // the whole ClientHello was read, and could be understood
	name string // its server name: "" if it has none, or was not read
}

// sniff reads what a client sends first. If that begins a TLS handshake, it
// reads on, for a little while, until it has the whole ClientHello and the
// server name in it. It never waits for a client that has said nothing yet. All
// that it read is returned, to be passed on as it is, with the error of the
// last read: io.EOF if the client has finished sending. A ClientHello that is
// too slow, too large or not understood is not done; whether it then goes on
// is the caller's to say. heard, if not nil, is called once the client has
// said something, or has ended.
func sniff(c net.Conn, wait time.Duration, room *atomic.Int64, heard func()) (data []byte, h hello, err error) {
	data = make([]byte, firstRead)
	n, err := c.Read(data)
	data = data[:n]
	if heard != nil {
		heard()
	}
	if err != nil || !startsTLS(data) {
		return data, h, err
	}
	h.tls = true
	_ = c.SetReadDeadline(time.Now().Add(wait))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	var taken int64
	defer func() { room.Add(taken) }()
	var p helloParse
	for {
		name, state := p.next(data)
		if state == helloDone {
			h.done, h.name = true, name
			return data, h, err
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			// A very slow ClientHello, or not one after all.
			return data, h, nil
		}
		if state == helloNot || err != nil {
			return data, h, err
		}
		if len(data) == cap(data) {
			size := min(2*cap(data), maxHelloRead)
			if size == cap(data) {
				return data, h, nil
			}
			if more := 2 * int64(size-max(cap(data), smallHello)); more > 0 {
				if room.Add(-more) < 0 {
					room.Add(more)
					return data, h, nil
				}
				taken += more
			}
			data = append(make([]byte, 0, size), data...)
		}
		n, err = c.Read(data[len(data):cap(data)])
		data = data[:len(data)+n]
	}
}

// startsTLS reports what may be the beginning of a TLS handshake record.
func startsTLS(data []byte) bool {
	return len(data) > 0 && data[0] == 0x16 && (len(data) < 2 || data[1] == 0x03)
}

type helloState int

const (
	helloShort helloState = iota // not all of it yet
	helloDone                    // read, with the name if there is one
	helloNot                     // not a ClientHello that can be read
)

// helloName finds the server name of the ClientHello that data begins with. A
// ClientHello may be split over several records.
func helloName(data []byte) (string, helloState) {
	var p helloParse
	return p.next(data)
}

// helloParse reads a ClientHello as its records come: each is looked at once,
// however little comes at a time.
type helloParse struct {
	at        int    // where the next record begins
	handshake []byte // what the records so far carried
}

// next goes on with what was read, which has grown since the last time.
func (p *helloParse) next(data []byte) (string, helloState) {
	for {
		rest := data[p.at:]
		if len(rest) < 5 {
			return "", helloShort
		}
		if rest[0] != 0x16 || rest[1] != 0x03 {
			return "", helloNot
		}
		size := int(binary.BigEndian.Uint16(rest[3:5]))
		if size == 0 || size > 1<<14 {
			return "", helloNot
		}
		if len(rest) < 5+size {
			return "", helloShort
		}
		p.handshake = append(p.handshake, rest[5:5+size]...)
		p.at += 5 + size
		if len(p.handshake) < 4 {
			continue
		}
		if p.handshake[0] != 1 { // client_hello
			return "", helloNot
		}
		length := int(p.handshake[1])<<16 | int(p.handshake[2])<<8 | int(p.handshake[3])
		if length > maxHello {
			return "", helloNot
		}
		if len(p.handshake) >= 4+length {
			name, ok := serverName(p.handshake[4 : 4+length])
			if !ok {
				return "", helloNot
			}
			return name, helloDone
		}
	}
}

// serverName reads the body of a ClientHello (RFC 8446 §4.1.2) as far as its
// server_name extension (RFC 6066 §3).
func serverName(b []byte) (string, bool) {
	if len(b) < 34 { // legacy_version, random
		return "", false
	}
	b = b[34:]
	var ok bool
	if b, ok = skip8(b); !ok { // legacy_session_id
		return "", false
	}
	if _, b, ok = take16(b); !ok { // cipher_suites
		return "", false
	}
	if b, ok = skip8(b); !ok { // legacy_compression_methods
		return "", false
	}
	if len(b) == 0 {
		return "", true // no extensions
	}
	extensions, rest, ok := take16(b)
	if !ok || len(rest) != 0 {
		return "", false
	}
	for len(extensions) > 0 {
		if len(extensions) < 2 {
			return "", false
		}
		kind := binary.BigEndian.Uint16(extensions)
		data, more, ok := take16(extensions[2:])
		if !ok {
			return "", false
		}
		extensions = more
		if kind != 0 { // server_name
			continue
		}
		list, rest, ok := take16(data)
		if !ok || len(rest) != 0 {
			return "", false
		}
		for len(list) > 0 {
			nameType := list[0]
			name, more, ok := take16(list[1:])
			if !ok {
				return "", false
			}
			list = more
			if nameType == 0 { // host_name
				return hostName(name), true
			}
		}
		return "", true
	}
	return "", true
}

// hostName is a name as names are matched: lower case, without a final dot.
// Whatever else is in it stays, so that it matches nothing on a list.
func hostName(b []byte) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	if len(out) > 0 && out[len(out)-1] == '.' {
		out = out[:len(out)-1]
	}
	return string(out)
}

func skip8(b []byte) ([]byte, bool) {
	if len(b) < 1 || len(b) < 1+int(b[0]) {
		return nil, false
	}
	return b[1+int(b[0]):], true
}

func take16(b []byte) (field, rest []byte, ok bool) {
	if len(b) < 2 {
		return nil, nil, false
	}
	n := int(binary.BigEndian.Uint16(b))
	if len(b) < 2+n {
		return nil, nil, false
	}
	return b[2 : 2+n], b[2+n:], true
}
