// A small notes service: net/http, one third-party module, one JSON file under
// the data directory. It follows the sample protocol in ../README.md, so the
// acceptance scripts can talk to every sample in the same way.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// Version is what /api/info reports. The acceptance scripts change this line
// to make a second version.
const Version = "1"

type Note struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// Store keeps the notes in one JSON file, so data survives a restart and a
// change of version.
type Store struct {
	mu   sync.Mutex
	path string
}

func (s *Store) load() ([]Note, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return []Note{}, nil
	}
	if err != nil {
		return nil, err
	}
	notes := []Note{}
	return notes, json.Unmarshal(data, &notes)
}

func (s *Store) List() ([]Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

func (s *Store) Add(text string) (Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	notes, err := s.load()
	if err != nil {
		return Note{}, err
	}
	note := Note{ID: uuid.NewString(), Text: text, At: time.Now().UTC()}
	data, err := json.Marshal(append(notes, note))
	if err != nil {
		return Note{}, err
	}
	next := s.path + ".next"
	if err := os.WriteFile(next, data, 0o600); err != nil {
		return Note{}, err
	}
	return note, os.Rename(next, s.path)
}

// secretDigest reports whether the secret arrived without revealing it.
func secretDigest(value string) map[string]any {
	if value == "" {
		return map[string]any{"set": false}
	}
	sum := sha256.Sum256([]byte(value))
	return map[string]any{"set": true, "sha256": hex.EncodeToString(sum[:])}
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// Handler is the whole application. selfURL is where the service reaches itself.
func Handler(store *Store, selfURL string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{
			"app": "sample-go", "language": "go", "version": Version, "mode": os.Getenv("APP_MODE"),
			"secret": secretDigest(os.Getenv("API_TOKEN")),
		})
	})
	mux.HandleFunc("GET /api/self", func(w http.ResponseWriter, r *http.Request) {
		client := &http.Client{Timeout: 3 * time.Second}
		res, err := client.Get(selfURL + "/health")
		if err != nil {
			reply(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		res.Body.Close()
		reply(w, http.StatusOK, map[string]any{"ok": res.StatusCode == http.StatusOK, "status": res.StatusCode})
	})
	mux.HandleFunc("GET /api/notes", func(w http.ResponseWriter, r *http.Request) {
		notes, err := store.List()
		if err != nil {
			reply(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		reply(w, http.StatusOK, map[string]any{"notes": notes})
	})
	mux.HandleFunc("POST /api/notes", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&input); err != nil || strings.TrimSpace(input.Text) == "" {
			reply(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
			return
		}
		note, err := store.Add(strings.TrimSpace(input.Text))
		if err != nil {
			reply(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		reply(w, http.StatusCreated, note)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page)
	})
	return mux
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	host, port := env("HOST", "127.0.0.1"), env("PORT", "8080")
	dir := env("POGO_DATA_DIR", "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatal(err)
	}
	store := &Store{path: filepath.Join(dir, "notes.json")}
	server := &http.Server{Addr: net.JoinHostPort(host, port), Handler: Handler(store, "http://127.0.0.1:"+port), ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("sample-go %s listening on %s", Version, server.Addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// Addresses are relative: the platform serves the page under a path of its own.
const page = `<!doctype html>
<html lang="zh"><meta charset="utf-8"><title>便签（Go）</title>
<h1>便签（Go）</h1>
<form id="add"><input name="text" placeholder="写一条" required><button>记下</button></form>
<ul id="notes"></ul>
<script>
const list = document.querySelector('#notes');
async function load() {
  const { notes } = await (await fetch('api/notes')).json();
  list.replaceChildren(...notes.map(note => Object.assign(document.createElement('li'), { textContent: note.text })));
}
document.querySelector('#add').onsubmit = async event => {
  event.preventDefault();
  const field = event.target.elements.text;
  await fetch('api/notes', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text: field.value }) });
  field.value = '';
  load();
};
load();
</script></html>
`
