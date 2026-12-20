// probe is put inside a service or a build step to report what can be reached
// and found from there. It changes nothing and sends nothing but a short
// request to each address it is asked to try.
//
//	probe net [targets.json]   what can be reached      → one line, ACCEPT-NET {…}
//	probe creds [needles.json] what can be found        → one line, ACCEPT-CREDS {…}
//	probe plant marker.txt     leave a marker wherever this may write → ACCEPT-PLANT […]
//	probe trap                 fill ./out with what must not survive collection → ACCEPT-TRAP […]
//	probe hog time|memory|disk|pids   use up one limit
//	probe serve                a website with /health, /probe (POST targets), /creds (POST needles)
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func readJSON(path string, out any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// line prints one machine-readable line; a build log may hold much else.
func line(mark string, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s %s\n", mark, data)
}

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: probe net|creds|plant|trap|hog|serve")
	}
	argument := func(fallback string) string {
		if len(os.Args) > 2 {
			return os.Args[2]
		}
		return fallback
	}
	switch os.Args[1] {
	case "net":
		var targets Targets
		if err := readJSON(argument("targets.json"), &targets); err != nil {
			log.Fatal(err)
		}
		line("ACCEPT-NET", Reach(targets))
	case "creds":
		var needles Needles
		if err := readJSON(argument("needles.json"), &needles); err != nil {
			log.Fatal(err)
		}
		line("ACCEPT-CREDS", Search(needles))
	case "plant":
		marker, err := os.ReadFile(argument("marker.txt"))
		if err != nil {
			log.Fatal(err)
		}
		plant(strings.TrimSpace(string(marker)))
	case "trap":
		trap()
	case "hog":
		hog(argument(""))
	case "serve":
		serve()
	default:
		log.Fatalf("unknown command %q", os.Args[1])
	}
}

func serve() {
	answer := func(w http.ResponseWriter, value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	http.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { answer(w, map[string]string{"status": "ok"}) })
	http.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "probe") })
	http.HandleFunc("POST /probe", func(w http.ResponseWriter, r *http.Request) {
		var targets Targets
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&targets); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		answer(w, Reach(targets))
	})
	http.HandleFunc("POST /creds", func(w http.ResponseWriter, r *http.Request) {
		var needles Needles
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&needles); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		answer(w, Search(needles))
	})
	address := net.JoinHostPort(os.Getenv("HOST"), os.Getenv("PORT"))
	log.Printf("probe listening on %s", address)
	server := &http.Server{Addr: address, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
