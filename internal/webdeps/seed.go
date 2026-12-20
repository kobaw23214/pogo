package webdeps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// An installation may come with exports for its base library: an offline
// bundle has them in managed-web/deps-seed/, which is the proxy's seed
// directory. When the proxy starts it imports each of them into the base
// library, once: what it has imported, it keeps in its state, by the name, size
// and time of the file. A file that changes is imported again, and adds to what
// the base library has; nothing is removed for it. Of a file that is here with
// other content, the one here stays.

const (
	seedsFile = "seeds.json"
	// seedRetry: how long a seed that cannot be imported yet (another import
	// goes on) waits.
	seedRetry = 3 * time.Second
)

type seedRecord struct {
	Name     string            `json:"name"`
	Size     int64             `json:"size"`
	Modified time.Time         `json:"modified"`
	SHA256   string            `json:"sha256,omitempty"`
	State    string            `json:"state"`
	At       time.Time         `json:"at"`
	Result   *api.ImportResult `json:"result,omitempty"`
	Error    string            `json:"error,omitempty"`
	Code     string            `json:"code,omitempty"`
}

type seeds struct {
	dir, file string
	mu        sync.Mutex
	records   map[string]seedRecord // by name
	current   string                // being imported
	waiting   []string              // to be imported
}

func newSeeds(dir, stateDir string) *seeds {
	s := &seeds{dir: dir, file: filepath.Join(stateDir, seedsFile), records: map[string]seedRecord{}}
	if data, err := os.ReadFile(s.file); err == nil {
		var list []seedRecord
		if json.Unmarshal(data, &list) == nil {
			for _, r := range list {
				s.records[r.Name] = r
			}
		}
	}
	return s
}

// files are the exports in the directory, by name.
func (s *seeds) files() []os.FileInfo {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	var out []os.FileInfo
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".tar") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if info, err := e.Info(); err == nil {
			out = append(out, info)
		}
	}
	slices.SortFunc(out, func(a, b os.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
	return out
}

func (r seedRecord) of(info os.FileInfo) bool {
	return r.Size == info.Size() && r.Modified.Equal(info.ModTime().UTC())
}

// seed imports what the seed directory has and the base library has not had yet.
func (p *Proxy) seed() {
	s := p.seeds
	select {
	case <-p.cache.counted:
	case <-p.ctx.Done():
		return
	}
	var todo []os.FileInfo
	s.mu.Lock()
	for _, info := range s.files() {
		if r, ok := s.records[info.Name()]; ok && r.State == api.SeedDone && r.of(info) {
			continue
		}
		todo = append(todo, info)
		s.waiting = append(s.waiting, info.Name())
	}
	s.mu.Unlock()
	for _, info := range todo {
		s.mu.Lock()
		s.waiting = slices.DeleteFunc(s.waiting, func(name string) bool { return name == info.Name() })
		s.current = info.Name()
		s.mu.Unlock()
		record := p.seedOne(info)
		s.mu.Lock()
		s.current = ""
		s.records[record.Name] = record
		s.mu.Unlock()
		if p.ctx.Err() != nil {
			return
		}
		if err := s.save(); err != nil {
			p.opts.Logf("seed: what was imported cannot be kept: %v", err)
		}
	}
}

// seedOne imports one file, waiting while another import goes on.
func (p *Proxy) seedOne(info os.FileInfo) seedRecord {
	record := seedRecord{Name: info.Name(), Size: info.Size(), Modified: info.ModTime().UTC()}
	for {
		result, digest, err := p.seedImport(filepath.Join(p.seeds.dir, info.Name()))
		var known *api.Error
		if errors.As(err, &known) && (known.Code == api.CodeBusy || known.Code == api.CodeReviewWaiting) {
			select {
			case <-time.After(seedRetry):
				continue
			case <-p.ctx.Done():
				err = p.ctx.Err()
			}
		}
		record.At, record.SHA256 = p.opts.now().UTC(), digest
		if err != nil {
			record.State, record.Error = api.SeedFailed, err.Error()
			if errors.As(err, &known) {
				record.Code = known.Code
			}
			if p.ctx.Err() == nil {
				p.opts.Logf("seed: %s was not imported: %v", info.Name(), err)
			}
			return record
		}
		record.State, record.Result = api.SeedDone, &result
		p.opts.Logf("seed: %s is in the base library: %d entries added, %d present, %d lists merged, %d MiB", info.Name(), result.Added, result.Present, result.Merged, result.Bytes>>20)
		return record
	}
}

func (p *Proxy) seedImport(path string) (api.ImportResult, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return api.ImportResult{}, "", err
	}
	defer f.Close()
	sum := sha256.New()
	result, err := p.cache.takeIn(p.ctx, io.TeeReader(f, sum), api.ImportOptions{Base: true, Conflicts: api.ConflictsKeep})
	return result, hex.EncodeToString(sum.Sum(nil)), err
}

func (s *seeds) save() error {
	s.mu.Lock()
	list := make([]seedRecord, 0, len(s.records))
	for _, r := range s.records {
		list = append(list, r)
	}
	s.mu.Unlock()
	slices.SortFunc(list, func(a, b seedRecord) int { return strings.Compare(a.Name, b.Name) })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.file), ".seeds-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.file)
}

// view is what the state says of the seeds: of each file in the directory,
// and of those that were imported and are not there any more.
func (s *seeds) view() []api.Seed {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []api.Seed{}
	listed := map[string]bool{}
	for _, info := range s.files() {
		listed[info.Name()] = true
		seed := api.Seed{Name: info.Name(), Bytes: info.Size()}
		r, known := s.records[info.Name()]
		switch {
		case s.current == info.Name():
			seed.State = api.SeedImporting
		case slices.Contains(s.waiting, info.Name()):
			seed.State = api.SeedPending
		case known && r.of(info):
			seed.State, seed.SHA256, seed.At, seed.Result, seed.Error, seed.Code = r.State, r.SHA256, r.At, r.Result, r.Error, r.Code
		default:
			// A file that has come since the proxy started: it is imported at the next start.
			seed.State = api.SeedNew
		}
		out = append(out, seed)
	}
	for name, r := range s.records {
		if !listed[name] && r.State == api.SeedDone {
			out = append(out, api.Seed{Name: name, Bytes: r.Size, SHA256: r.SHA256, State: api.SeedDone, At: r.At, Result: r.Result, Gone: true})
		}
	}
	slices.SortFunc(out, func(a, b api.Seed) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// seedDir checks the directory that a proxy is given.
func seedDir(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("the seed directory must be an absolute path")
	}
	if info, err := os.Stat(dir); err != nil && !errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
		return "", fmt.Errorf("the seed directory cannot be read: %s", dir)
	}
	return filepath.Clean(dir), nil
}
