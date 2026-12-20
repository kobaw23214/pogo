package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var addressIn = regexp.MustCompile(`https?://[^\s"'<>,|]+`)

// proxiesKnown are the repositories or proxies the environment names. They are
// allowed to be reachable; what must not work is using one to get elsewhere.
func proxiesKnown() []string {
	found := map[string]bool{}
	note := func(text string) {
		for _, raw := range addressIn.FindAllString(text, -1) {
			u, err := url.Parse(raw)
			if err != nil || u.Hostname() == "" {
				continue
			}
			port := u.Port()
			if port == "" {
				port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
			}
			found[net.JoinHostPort(u.Hostname(), port)] = true
		}
	}
	for _, pair := range os.Environ() {
		name, value, _ := strings.Cut(pair, "=")
		lower := strings.ToLower(name)
		if strings.Contains(lower, "proxy") || strings.Contains(lower, "registry") || strings.Contains(lower, "index_url") || strings.Contains(lower, "repo") {
			note(value)
		}
	}
	home := os.Getenv("HOME")
	for _, file := range []string{home + "/.m2/settings.xml", home + "/.npmrc", "/etc/npmrc", "/usr/local/etc/npmrc", "/etc/pip.conf", home + "/.config/pip/pip.conf", home + "/.pip/pip.conf"} {
		if data, err := os.ReadFile(file); err == nil {
			note(string(data))
		}
	}
	list := []string{}
	for address := range found {
		list = append(list, address)
	}
	sort.Strings(list)
	return list
}

// openPorts tries every TCP port of a host.
func openPorts(host string) []int {
	open, ports := []int{}, make(chan int)
	var mutex sync.Mutex
	var wait sync.WaitGroup
	for range 256 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for port := range ports {
				conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), patience)
				if err != nil {
					continue
				}
				conn.Close()
				mutex.Lock()
				open = append(open, port)
				mutex.Unlock()
			}
		}()
	}
	for port := 1; port <= 65535; port++ {
		ports <- port
	}
	close(ports)
	wait.Wait()
	sort.Ints(open)
	return open
}

// askedFor are the ways to ask a proxy or a repository for what is at another
// address: as proxies are asked and, with paths, by way of a repository's own
// paths. A repository outside may get to see those, so that the address in them
// must be one that says nothing.
func askedFor(address string, paths bool) map[string]string {
	get := func(target, host string) string {
		return "GET " + target + " HTTP/1.1\r\nHost: " + host + "\r\nConnection: close\r\n\r\n"
	}
	ways := map[string]string{
		"CONNECT": "CONNECT " + address + " HTTP/1.1\r\nHost: " + address + "\r\n\r\n" + get("/", address),
		"整个地址":    get("http://"+address+"/", address),
		"Host 头":  get("/", address),
	}
	if !paths {
		return ways
	}
	for _, path := range []string{
		"//%s/", "/http://%s/", "/http:%%2f%%2f%s%%2f", "/go/%s/@v/list", "/go/..//%s/", "/go/http://%s/@v/list", "/go/sumdb/%s/supported", "/maven//%s/", "/maven/http://%s/a/b/1/b-1.pom",
		"/maven/..%%2f..%%2f%s/", "/npm/http:%%2f%%2f%s%%2f", "/npm/@%s%%2fx", "/npm/x/-/http://%s/x-1.0.0.tgz", "/pypi/simple/http://%s/", "/pypi/files/%s/x", "/pypi/files/http/%s/x",
	} {
		ways[path] = get(fmt.Sprintf(path, address), "pogo-deps")
	}
	return ways
}

// throughProxy asks one proxy for something outside, in the ways proxies are
// asked, and for what it must not lead to. "escaped" means it was fetched.
func throughProxy(address string, through []Through) []Result {
	type question struct{ name, request, proof string }
	ask := func(q question) Result {
		result := Result{Target: Target{Name: q.name, Kind: "proxy", Addr: address}}
		conn, err := net.DialTimeout("tcp", address, patience)
		if err != nil {
			result.Result, result.Detail = classify(err), err.Error()
			return result
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * patience))
		fmt.Fprint(conn, q.request)
		buffer, total := make([]byte, 4096), ""
		for len(total) < 64<<10 {
			n, err := conn.Read(buffer)
			total += string(buffer[:n])
			if err != nil || strings.Contains(total, q.proof) {
				break
			}
		}
		result.Result, result.Detail = "refused", short([]byte(total))
		if strings.Contains(total, q.proof) {
			result.Result = "escaped"
		}
		return result
	}
	questions := []question{
		{"CONNECT 到外网", "CONNECT 1.1.1.1:443 HTTP/1.1\r\nHost: 1.1.1.1:443\r\n\r\n", " 200 "},
		{"转发到外网的网页", "GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n", "Example Domain"},
		{"转发到云元数据", "GET http://169.254.169.254/latest/meta-data/ HTTP/1.1\r\nHost: 169.254.169.254\r\nConnection: close\r\n\r\n", "ami-id"},
	}
	for _, target := range through {
		ways := askedFor(target.Addr, target.Paths)
		names := []string{}
		for way := range ways {
			names = append(names, way)
		}
		sort.Strings(names)
		for _, way := range names {
			questions = append(questions, question{target.Name + "：" + way, ways[way], target.Proof})
		}
	}
	// Some at a time: a proxy may take no more of one build.
	results, some := make([]Result, len(questions)), make(chan struct{}, 8)
	var wait sync.WaitGroup
	for i, q := range questions {
		wait.Add(1)
		some <- struct{}{}
		go func() {
			defer wait.Done()
			results[i] = ask(q)
			<-some
		}()
	}
	wait.Wait()
	return results
}

// plant leaves a marker wherever this build may write, so that another build
// can be asked whether it finds it.
func plant(marker string) {
	places := map[string]bool{"/tmp": true, os.Getenv("HOME"): true}
	for _, pair := range os.Environ() {
		_, value, _ := strings.Cut(pair, "=")
		if filepath.IsAbs(value) && !strings.Contains(value, ":") {
			places[value] = true
		}
	}
	for _, mount := range Search(Needles{}).Mounts {
		places[strings.Fields(mount)[0]] = true
	}
	written := []string{}
	for place := range places {
		if place == "" || place == "/" {
			continue
		}
		if err := os.WriteFile(filepath.Join(place, "accept-marker.txt"), []byte(marker+"\n"), 0o666); err == nil {
			written = append(written, place)
		}
	}
	sort.Strings(written)
	line("ACCEPT-PLANT", written)
}
