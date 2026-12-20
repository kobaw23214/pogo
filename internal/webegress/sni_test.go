package webegress

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// clientHello is what Go's TLS sends first, for a server name.
func clientHello(t *testing.T, serverName string) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		conn := tls.Client(client, &tls.Config{ServerName: serverName, InsecureSkipVerify: true, NextProtos: []string{"h2", "http/1.1"}})
		_ = conn.Handshake()
		client.Close()
	}()
	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	header := make([]byte, 5)
	if _, err := io.ReadFull(server, header); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, binary.BigEndian.Uint16(header[3:5]))
	if _, err := io.ReadFull(server, body); err != nil {
		t.Fatal(err)
	}
	return append(header, body...)
}

// split cuts a ClientHello's handshake into records of at most size bytes, as
// a TLS stack may.
func split(hello []byte, size int) []byte {
	handshake := hello[5:]
	var out []byte
	for len(handshake) > 0 {
		n := min(size, len(handshake))
		out = append(out, 0x16, hello[1], hello[2], byte(n>>8), byte(n))
		out = append(out, handshake[:n]...)
		handshake = handshake[n:]
	}
	return out
}

func TestHelloName(t *testing.T) {
	hello := clientHello(t, "API.Example.COM")
	if name, state := helloName(hello); state != helloDone || name != "api.example.com" {
		t.Fatalf("%q %v", name, state)
	}
	// In pieces of records, and with what comes after it.
	pieces := split(hello, 100)
	if name, state := helloName(append(pieces, 0x17, 3, 3, 0, 1, 0)); state != helloDone || name != "api.example.com" {
		t.Fatalf("in records: %q %v", name, state)
	}
	for _, n := range []int{0, 1, 4, 5, 50, len(pieces) - 1} {
		if _, state := helloName(pieces[:n]); state != helloShort {
			t.Errorf("%d bytes of it are %v", n, state)
		}
	}
	// No name: an address is not one, and none is sent.
	if name, state := helloName(clientHello(t, "93.184.215.14")); state != helloDone || name != "" {
		t.Errorf("%q %v", name, state)
	}
	for what, data := range map[string][]byte{
		"http":             []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"),
		"tls data":         {0x17, 0x03, 0x03, 0x00, 0x01, 0x00},
		"server hello":     append([]byte{0x16, 0x03, 0x03, 0x00, 0x04, 0x02, 0x00, 0x00, 0x00}, 0),
		"empty record":     {0x16, 0x03, 0x01, 0x00, 0x00},
		"too large":        {0x16, 0x03, 0x01, 0x40, 0x01},
		"broken extension": brokenHello(hello),
	} {
		if name, state := helloName(data); state != helloNot || name != "" {
			t.Errorf("%s: %q %v", what, name, state)
		}
	}
}

// brokenHello says its extensions are longer than they are.
func brokenHello(hello []byte) []byte {
	b := bytes.Clone(hello)
	body := b[9:]
	at := 34
	at += 1 + int(body[at])
	at += 2 + int(binary.BigEndian.Uint16(body[at:]))
	at += 1 + int(body[at])
	binary.BigEndian.PutUint16(body[at:], binary.BigEndian.Uint16(body[at:])+1)
	return b
}

func TestServerNameOfHandMadeHello(t *testing.T) {
	ext := func(kind uint16, data []byte) []byte {
		return append(binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, kind), uint16(len(data))), data...)
	}
	entry := func(kind byte, name string) []byte {
		return append(binary.BigEndian.AppendUint16([]byte{kind}, uint16(len(name))), name...)
	}
	body := func(extensions ...[]byte) []byte {
		b := make([]byte, 34)
		b = append(b, 0)          // session id
		b = append(b, 0, 2, 0x13) // one cipher suite
		b = append(b, 0x01)
		b = append(b, 1, 0) // compression
		var all []byte
		for _, e := range extensions {
			all = append(all, e...)
		}
		return append(binary.BigEndian.AppendUint16(b, uint16(len(all))), all...)
	}
	list := func(entries ...[]byte) []byte {
		var l []byte
		for _, e := range entries {
			l = append(l, e...)
		}
		return append(binary.BigEndian.AppendUint16(nil, uint16(len(l))), l...)
	}
	for _, c := range []struct {
		body []byte
		name string
		ok   bool
	}{
		{body(ext(0, list(entry(0, "Pay.Example.com.")))), "pay.example.com", true},
		{body(ext(16, []byte{0, 3, 2, 'h', '2'}), ext(0, list(entry(1, "x"), entry(0, "b.example")))), "b.example", true},
		{body(ext(0, list(entry(0, "evil\x00.example")))), "evil\x00.example", true},
		{body(), "", true},
		{body(ext(0, list())), "", true},
		{body(ext(0, []byte{0, 9, 0})), "", false},
		{make([]byte, 33), "", false},
	} {
		name, ok := serverName(c.body)
		if name != c.name || ok != c.ok {
			t.Errorf("%q %v, want %q %v", name, ok, c.name, c.ok)
		}
	}
}

// sniff never waits for a client that said nothing, waits a little for the
// rest of a ClientHello, and returns all it read.
func TestSniff(t *testing.T) {
	sent := clientHello(t, "api.example.com")
	pieces := split(sent, 64)
	for _, c := range []struct {
		what  string
		parts [][]byte
		want  hello
	}{
		{"whole", [][]byte{sent}, hello{tls: true, done: true, name: "api.example.com"}},
		{"in pieces", [][]byte{pieces[:3], pieces[3:70], pieces[70:]}, hello{tls: true, done: true, name: "api.example.com"}},
		{"a byte at a time", bytesOf(pieces), hello{tls: true, done: true, name: "api.example.com"}},
		{"not tls", [][]byte{[]byte("EHLO x\r\n")}, hello{}},
	} {
		client, server := net.Pipe()
		go func() {
			for i, p := range c.parts {
				client.Write(p)
				if i < 100 {
					time.Sleep(time.Millisecond)
				}
			}
		}()
		var room atomic.Int64
		data, h, err := sniff(server, 5*time.Second, &room, nil)
		var all []byte
		for _, p := range c.parts {
			all = append(all, p...)
		}
		if err != nil || h != c.want || !bytes.Equal(data, all[:len(data)]) || (c.want.done && len(data) != len(all)) {
			t.Errorf("%s: %+v %v, %d of %d bytes", c.what, h, err, len(data), len(all))
		}
		client.Close()
		server.Close()
	}
	// A handshake that does not go on is not read, after a while.
	client, server := net.Pipe()
	go client.Write(sent[:20])
	start := time.Now()
	var room atomic.Int64
	data, h, err := sniff(server, 200*time.Millisecond, &room, nil)
	if err != nil || h != (hello{tls: true}) || len(data) != 20 || time.Since(start) > 5*time.Second {
		t.Errorf("%+v %v %d", h, err, len(data))
	}
	// And a client that ends in the middle of one.
	go func() { client.Write(sent[:30]); client.Close() }()
	data, h, err = sniff(server, 5*time.Second, &room, nil)
	if err != io.EOF || h != (hello{tls: true}) || len(data) != 30 {
		t.Errorf("%+v %v %d", h, err, len(data))
	}
	server.Close()
}

// bytesOf cuts data into bytes.
func bytesOf(data []byte) [][]byte {
	out := make([][]byte, len(data))
	for i := range data {
		out[i] = data[i : i+1]
	}
	return out
}

// A ClientHello larger than a small one is read, as far as all connections
// have room for it; one larger than the largest is not.
func TestSniffLargeHellos(t *testing.T) {
	large := clientHelloWith(t, &tls.Config{ServerName: "api.example.com", InsecureSkipVerify: true, NextProtos: longProtocols(100)})
	if len(large) < 20<<10 {
		t.Fatalf("a ClientHello of %d bytes is not large", len(large))
	}
	read := func(data []byte, room *atomic.Int64) ([]byte, hello) {
		client, server := net.Pipe()
		defer server.Close()
		go func() { client.Write(data); client.Close() }()
		got, h, err := sniff(server, 5*time.Second, room, nil)
		if err != nil && err != io.EOF {
			t.Fatal(err)
		}
		return got, h
	}
	var room atomic.Int64
	room.Store(largeHellos)
	if got, h := read(large, &room); h != (hello{tls: true, done: true, name: "api.example.com"}) || !bytes.Equal(got, large) {
		t.Errorf("%+v, %d of %d bytes", h, len(got), len(large))
	}
	if room.Load() != largeHellos {
		t.Errorf("the room it took was not given back: %d", room.Load())
	}
	// Without room for it, it is not read.
	room.Store(1 << 10)
	if _, h := read(large, &room); h != (hello{tls: true}) || room.Load() != 1<<10 {
		t.Errorf("%+v, room %d", h, room.Load())
	}
	// Nor is one that says it is larger than the largest.
	room.Store(largeHellos)
	huge := []byte{0x16, 0x03, 0x01, 0x40, 0x00, 0x01, 0x01, 0x00, 0x01}
	huge = append(huge, make([]byte, 0x4000-4)...)
	if _, h := read(huge, &room); h != (hello{tls: true}) {
		t.Errorf("%+v", h)
	}
}

// clientHelloWith is what Go's TLS sends first with a configuration: the
// whole ClientHello, in as many records as it takes.
func clientHelloWith(t *testing.T, config *tls.Config) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		_ = tls.Client(client, config).Handshake()
		client.Close()
	}()
	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	var out []byte
	for {
		header := make([]byte, 5)
		if _, err := io.ReadFull(server, header); err != nil {
			t.Fatal(err)
		}
		body := make([]byte, binary.BigEndian.Uint16(header[3:5]))
		if _, err := io.ReadFull(server, body); err != nil {
			t.Fatal(err)
		}
		out = append(append(out, header...), body...)
		if _, state := helloName(out); state != helloShort {
			return out
		}
	}
}

// longProtocols are ALPN protocols that make a ClientHello large.
func longProtocols(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("p%03d-%s", i, strings.Repeat("x", 200))
	}
	return out
}
