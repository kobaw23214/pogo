// A small website used to probe what a managed website can and cannot do.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

func dial(network, target string) string {
	c, err := net.DialTimeout(network, target, 2*time.Second)
	if err != nil {
		return "ERR " + err.Error()
	}
	defer c.Close()
	if network == "udp" {
		if _, err := c.Write([]byte("x")); err != nil {
			return "ERR write " + err.Error()
		}
		return "SENT"
	}
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintf(c, "GET /health HTTP/1.0\r\nHost: probe\r\n\r\n")
	b, err := io.ReadAll(io.LimitReader(c, 256))
	if len(b) == 0 {
		if err != nil {
			return "CONNECTED, no answer: " + err.Error()
		}
		return "CONNECTED, closed without data"
	}
	return "CONNECTED, answered: " + strings.SplitN(string(b), "\r\n", 2)[0]
}

func main() {
	port := os.Getenv("PORT")
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	http.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		f, _ := w.(http.Flusher)
		for i := 0; i < 3; i++ {
			fmt.Fprintf(w, "chunk %d\n", i)
			if f != nil {
				f.Flush()
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	http.HandleFunc("/probe", func(w http.ResponseWriter, r *http.Request) {
		res := map[string]string{"uid": fmt.Sprint(os.Getuid()), "goroutines": fmt.Sprint(runtime.NumGoroutine())}
		if ifs, err := net.Interfaces(); err != nil {
			res["interfaces"] = "ERR " + err.Error()
		} else {
			names := []string{}
			for _, i := range ifs {
				addrs, _ := i.Addrs()
				a := []string{}
				for _, x := range addrs {
					a = append(a, x.String())
				}
				names = append(names, i.Name+"="+strings.Join(a, "+"))
			}
			res["interfaces"] = strings.Join(names, " ")
		}
		q := r.URL.Query()
		for _, t := range strings.Split(q.Get("tcp"), ",") {
			if t != "" {
				res["tcp "+t] = dial("tcp", t)
			}
		}
		for _, t := range strings.Split(q.Get("udp"), ",") {
			if t != "" {
				res["udp "+t] = dial("udp", t)
			}
		}
		for _, n := range strings.Split(q.Get("dns"), ",") {
			if n == "" {
				continue
			}
			if a, err := net.LookupHost(n); err != nil {
				res["dns "+n] = "ERR " + err.Error()
			} else {
				res["dns "+n] = strings.Join(a, ",")
			}
		}
		for _, dir := range []string{"/tmp", "/workspace", "/data", "/"} {
			if err := os.WriteFile(dir+"/.probe", []byte("x"), 0600); err != nil {
				res["write "+dir] = "ERR " + err.Error()
			} else {
				res["write "+dir] = "ok"
				os.Remove(dir + "/.probe")
			}
		}
		_ = json.NewEncoder(w).Encode(res)
	})
	if err := http.ListenAndServe("0.0.0.0:"+port, nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
