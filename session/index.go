// Package session's derived index: one SQLite file beside the transcripts.
//
// The JSONL files are the source of truth and stay exactly as they are; this
// index exists so a listing does not parse every transcript and a search does
// not grep them. It is a cache in the strict sense — every row is derived, any
// row can be rebuilt from its file, and deleting the database file loses
// nothing but time. Two properties follow, and both are load-bearing:
//
//   - Self-healing. List compares the directory against the index and
//     re-summarises whatever differs, so an index left stale by a crash, a
//     hand-copied file, or a version change converges on the next read. Claude
//     Code's sessions-index.json showed the alternative: a list that trusts a
//     stopped-updating index makes sessions invisible while their files sit
//     intact on disk.
//   - Never in the write path's way. touchIndex runs after the record is
//     safely appended and swallows its own failures; a caching layer that
//     could fail a transcript write is not a cache.
//
// Why SQLite rather than a JSON sidecar: the search needs an inverted index
// (FTS5 with the trigram tokenizer, which is what makes Chinese prose and
// error codes findable as substrings), the listing needs a keyed row per
// session, and both want crash-safe partial updates. A flat file buys none of
// that. Goose and opencode reached the same conclusion and moved their whole
// session stores into SQLite; keeping the transcripts as files takes the
// low-risk half of that migration and none of its rewrite.
package session

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

// IndexName is the index file, placed inside the session directory so
// POGO_SESSION_DIR relocates transcripts and index together (the malagent
// deployment mounts that directory as one volume).
const IndexName = "index.db"

// maxIndexTextRunes caps the searchable text per session, including separators.
const maxIndexTextRunes = 256 << 10

// indexWindow keeps ordinary transcripts intact. When the cap is exceeded,
// keep the opening context and give recent decisions three quarters of the
// budget. A newline between the two stretches prevents false substring matches
// even when both are taken from a single long message.
func indexWindow(texts []string, limit int) ([]string, bool) {
	remaining := limit - (len(texts) - 1)
	for _, text := range texts {
		if len(text) <= remaining*utf8.UTFMax {
			remaining -= utf8.RuneCountInString(text)
			if remaining >= 0 {
				continue
			}
		}
		head := limit / 4
		return append(indexEdge(texts, head, false), indexEdge(texts, limit-head-1, true)...), true
	}
	return texts, false
}

// indexEdge copies only a clipped boundary fragment. Large omitted messages
// must not be kept alive by a tiny substring while a whole directory rebuilds.
func indexEdge(texts []string, budget int, newest bool) []string {
	var parts []string
	for i := 0; i < len(texts) && budget > 0; i++ {
		j := i
		if newest {
			j = len(texts) - 1 - i
		}
		text := texts[j]
		if len(text) <= budget*utf8.UTFMax {
			if n := utf8.RuneCountInString(text); n <= budget {
				parts = append(parts, text)
				budget -= n + 1 // reserve a separator before the next message
				continue
			}
		}
		if newest {
			start := len(text)
			for range budget {
				_, size := utf8.DecodeLastRuneInString(text[:start])
				start -= size
			}
			text = text[start:]
		} else {
			for end := range text {
				if budget == 0 {
					text = text[:end]
					break
				}
				budget--
			}
		}
		parts = append(parts, strings.Clone(text))
		break
	}
	if newest {
		slices.Reverse(parts)
	}
	return parts
}

// indexEnvPath resolves POGO_SESSION_INDEX: "" means the default location,
// "off" disables the index entirely, anything else is a file path. The escape
// hatch exists because the index is an optimisation — a user for whom it
// misbehaves should be able to turn it off without a rebuild.
func indexEnvPath() (path string, off bool) {
	switch v := os.Getenv("POGO_SESSION_INDEX"); {
	case strings.EqualFold(v, "off"):
		return "", true
	case v == "":
		return "", false
	default:
		return v, false
	}
}

// withIndex runs fn against a handle for dir's index and reports whether it
// ran. Handles are short-lived on purpose: SQLite open is cheap, a handle that
// outlives its operation holds the file open (which on Windows keeps the
// directory undeletable), and a clean close checkpoints the WAL away. Callers
// treat false as "fall back to the scan paths", never as failure.
func withIndex(dir string, fn func(*sql.DB) error) bool {
	path, off := indexEnvPath()
	if off || dir == "" {
		return false
	}
	if path == "" {
		path = filepath.Join(dir, IndexName)
	}
	// ToSlash: a Windows path inside a file: URI must not carry backslashes.
	// The DSN's shorthand params mirror mattn/go-sqlite3's keys; _txlock makes
	// every database/sql transaction take the write lock up front, which is
	// what keeps two coexisting pogo processes (terminal and web share the
	// default directory) from deadlocking on a deferred transaction's lock
	// upgrade.
	dsn := "file:" + filepath.ToSlash(path) +
		"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false
	}
	defer db.Close()
	if err := initSchema(db, dir); err != nil {
		return false
	}
	return fn(db) == nil
}

// Version 4 changes both the rune accounting and the searchable window.
// Even unchanged transcripts need new text and trigram rows.
const indexSchemaVersion = 4

// initSchema rebuilds a mismatched cache from the JSONL files. SearchWithin
// or an append may be the first operation after an upgrade, before any List.
// Publish the new version and its searchable rows in one transaction.
func initSchema(db *sql.DB, dir string) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version == indexSchemaVersion {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A concurrent opener may already have upgraded while we waited for
	// the write lock. Ordinary reads never take that lock.
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version == indexSchemaVersion {
		return err
	}
	if version != 0 {
		if _, err := tx.Exec(`DROP TABLE IF EXISTS sessions_fts; DROP TABLE IF EXISTS sessions;`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`
CREATE TABLE IF NOT EXISTS sessions (
	id       INTEGER PRIMARY KEY,
	sid      TEXT NOT NULL UNIQUE,
	path     TEXT NOT NULL,
	title    TEXT NOT NULL DEFAULT '',
	pinned   INTEGER NOT NULL DEFAULT 0,
	archived INTEGER NOT NULL DEFAULT 0,
	cwd      TEXT NOT NULL DEFAULT '',
	model    TEXT NOT NULL DEFAULT '',
	skills   TEXT NOT NULL DEFAULT '[]',
	messages INTEGER NOT NULL DEFAULT 0,
	created  INTEGER NOT NULL DEFAULT 0,
	updated  INTEGER NOT NULL DEFAULT 0,
	mtime    INTEGER NOT NULL DEFAULT 0,
	size     INTEGER NOT NULL DEFAULT 0,
	text     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS sessions_updated ON sessions(updated DESC);
CREATE VIRTUAL TABLE IF NOT EXISTS sessions_fts USING fts5(
	title, text,
	tokenize='trigram',
	content='', contentless_delete=1
);`)
	if err != nil {
		return err
	}
	// Keep only one transcript in memory during a full rebuild. As in
	// listIndexed, a temporarily unreadable file can heal on the next List.
	entries, err := listDirEntries(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		sum, size, err := loadSummary(filepath.Join(dir, entry.name))
		if err != nil {
			continue
		}
		if err := writeSummary(tx, sum, size); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`PRAGMA user_version = ` + fmt.Sprint(indexSchemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// touchIndex brings one session's row current after an append landed. It
// recomputes the summary from memory rather than tracking deltas: the walk it
// needs is the same one a disk re-summarise would do, the records are already
// in RAM, and correctness that depends on no delta bookkeeping stays correct
// after forks and rewinds change what "current" means.
func (s *Store) touchIndex() {
	st, err := os.Stat(s.path)
	if err != nil {
		return
	}
	sum := summariseRecords(s.path, s.records, s.head, s.parent, st.ModTime().UnixMilli())
	// A failure here leaves a stale row that heals on the next List; the
	// append itself already landed.
	withIndex(filepath.Dir(s.path), func(db *sql.DB) error {
		return writeSession(db, sum, st.Size())
	})
}

// writeSession upserts one summary and swaps its searchable text in a single
// transaction.
func writeSession(db *sql.DB, sum summary, size int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeSummary(tx, sum, size); err != nil {
		return err
	}
	return tx.Commit()
}

func writeSummary(tx *sql.Tx, sum summary, size int64) error {
	if err := upsertRow(tx, sum, size); err != nil {
		return err
	}
	return replaceFTS(tx, sum)
}

func upsertRow(tx *sql.Tx, sum summary, size int64) error {
	skills, err := json.Marshal(sum.info.Skills)
	if err != nil {
		skills = []byte("[]")
	}
	_, err = tx.Exec(`INSERT INTO sessions
		(sid, path, title, pinned, archived, cwd, model, skills, messages, created, updated, mtime, size, text)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(sid) DO UPDATE SET
		path=excluded.path, title=excluded.title, pinned=excluded.pinned, archived=excluded.archived,
		cwd=excluded.cwd, model=excluded.model, skills=excluded.skills,
		messages=excluded.messages, created=excluded.created,
		updated=excluded.updated, mtime=excluded.mtime, size=excluded.size,
		text=excluded.text`,
		sum.info.ID, sum.info.Path, sum.info.Title, b2i(sum.info.Pinned), b2i(sum.info.Archived),
		sum.info.Cwd, sum.info.Model, string(skills), sum.info.Messages,
		sum.info.Created, sum.info.Updated, sum.info.Updated, size, sum.text)
	return err
}

// replaceFTS swaps a session's searchable text. The table is contentless, so
// the old row is removed by rowid and a fresh one inserted — no triggers,
// because every writer already runs inside this one transaction.
func replaceFTS(tx *sql.Tx, sum summary) error {
	var id int64
	if err := tx.QueryRow(`SELECT id FROM sessions WHERE sid = ?`, sum.info.ID).Scan(&id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions_fts WHERE rowid = ?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO sessions_fts(rowid, title, text) VALUES (?,?,?)`,
		id, sum.info.Title, sum.text)
	return err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// fileEntry is a transcript as the directory sees it: the two facts whose
// change means the index's row for it is out of date.
type fileEntry struct {
	name  string
	mtime int64 // milliseconds
	size  int64
}

// listDirEntries lists the directory's transcript files with their stats —
// the shared input of both List paths.
func listDirEntries(dir string) ([]fileEntry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []fileEntry
	for _, e := range des {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, fileEntry{name: e.Name(), mtime: info.ModTime().UnixMilli(), size: info.Size()})
	}
	return out, nil
}

// loadSummary summarises one transcript from disk, reporting the size the
// index records alongside it.
func loadSummary(path string) (summary, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return summary{}, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return summary{}, 0, err
	}
	sum, err := parseSummary(f, path, st.ModTime().UnixMilli())
	return sum, st.Size(), err
}

// parseSummary streams a transcript file and walks its live branch. Bad lines
// are skipped exactly as Open and the old summarise skipped them; a scanner
// error is returned so a listing can leave a mid-read file out rather than
// show a half-parsed summary for it.
func parseSummary(f *os.File, path string, modTime int64) (summary, error) {
	var records []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil || r.ID == "" {
			continue
		}
		records = append(records, r)
	}
	if err := sc.Err(); err != nil {
		return summary{}, err
	}
	records, _ = committedRecords(records, nil)
	tip := ""
	if n := len(records); n > 0 {
		tip = records[n-1].ID
	}
	return summariseRecords(path, records, tip, nil, modTime), nil
}

// listIndexed serves List from the index, healing it on the way through.
//
// The rule is one comparison per file: a row whose mtime and size match the
// directory's view of the file is trusted, and anything else — new file,
// appended file, file the index never saw, row whose file is gone — is
// re-summarised from disk or dropped. That is the whole staleness story: an
// index that cannot drift undetected cannot pull a Claude Code and hide
// sessions behind a stuck cache.
func listIndexed(db *sql.DB, dir string, entries []fileEntry) ([]Info, error) {
	rows, err := db.Query(`SELECT sid, path, title, pinned, archived, cwd, model, skills, messages, created, updated, mtime, size FROM sessions`)
	if err != nil {
		return nil, err
	}
	type cached struct {
		info  Info
		mtime int64
		size  int64
	}
	have := map[string]cached{}
	for rows.Next() {
		var c cached
		var pinned, archived int
		var skills string
		if err := rows.Scan(&c.info.ID, &c.info.Path, &c.info.Title, &pinned, &archived, &c.info.Cwd,
			&c.info.Model, &skills, &c.info.Messages, &c.info.Created, &c.info.Updated,
			&c.mtime, &c.size); err != nil {
			rows.Close()
			return nil, err
		}
		c.info.Pinned = pinned != 0
		c.info.Archived = archived != 0
		_ = json.Unmarshal([]byte(skills), &c.info.Skills)
		have[c.info.ID] = c
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	var out []Info
	var refresh []summary
	var sizes []int64
	var stale []string // sids whose files are gone
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		sid := strings.TrimSuffix(e.name, ".jsonl")
		seen[sid] = true
		if c, ok := have[sid]; ok && c.mtime == e.mtime && c.size == e.size {
			out = append(out, c.info)
			continue
		}
		sum, size, err := loadSummary(filepath.Join(dir, e.name))
		if err != nil {
			continue // one unreadable file never hid the others; keep that
		}
		refresh = append(refresh, sum)
		sizes = append(sizes, size)
		out = append(out, sum.info)
	}
	for sid := range have {
		if !seen[sid] {
			stale = append(stale, sid)
		}
	}
	if len(refresh) > 0 || len(stale) > 0 {
		if err := writeHeals(db, refresh, sizes, stale); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func writeHeals(db *sql.DB, refresh []summary, sizes []int64, stale []string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, sum := range refresh {
		if err := writeSummary(tx, sum, sizes[i]); err != nil {
			return err
		}
	}
	for _, sid := range stale {
		var id int64
		if err := tx.QueryRow(`SELECT id FROM sessions WHERE sid = ?`, sid).Scan(&id); err != nil {
			if err == sql.ErrNoRows {
				continue
			}
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions_fts WHERE rowid = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE sid = ?`, sid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ForgetIndexed takes a deleted transcript out of its directory's index at
// once. Its row carries the conversation's searchable text, which must not
// outlive the conversation until the next List heals the index — and the
// subagents' folder is never listed. An index that is not there is not made.
func ForgetIndexed(transcript string) {
	dir := filepath.Dir(transcript)
	path, off := indexEnvPath()
	if off {
		return
	}
	if path == "" {
		path = filepath.Join(dir, IndexName)
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	sid := strings.TrimSuffix(filepath.Base(transcript), ".jsonl")
	withIndex(dir, func(db *sql.DB) error {
		return writeHeals(db, nil, nil, []string{sid})
	})
}

// Block is one quoted stretch of conversation around a cluster of matches:
// hits close enough to share one display window merge into a single block,
// distant ones quote separately. Text is the display form (whitespace
// collapsed, ellipses marking the cut); Anchor is the same window raw,
// byte-for-byte out of the message, so the web UI can find the message that
// holds it without any id plumbing between transcript and stream.
type Block struct {
	Text   string `json:"text"`
	Anchor string `json:"anchor"`
}

// maxHitBlocks caps how many quoted blocks one hit carries — the sidebar row
// answers "where in this session", not "every occurrence".
const maxHitBlocks = 4

// Hit is a search result: the session row plus how well it matched. bm25
// scores are negative with the best match nearest zero. Blocks quote the
// conversation around each cluster of matches — empty when only the title
// matched — so a result row can show *what* matched, not just *which*
// session did.
type Hit struct {
	Info
	Score  float64 `json:"score"`
	Blocks []Block `json:"blocks,omitempty"`
}

// Search finds sessions whose recorded conversation matches query, best match
// first. Without a usable index it degrades to a slow scan — search is rare
// enough that correctness everywhere beats fast only sometimes.
func Search(dir, query string, limit int) ([]Hit, error) {
	return search(dir, query, nil, limit)
}

// SearchWithin is Search over the sessions named in ids only. The restriction
// applies before ranking and the limit, so a caller allowed to see only some
// sessions — one owner's conversations with one Agent — never loses its hits
// to better-ranked sessions it cannot see. No ids means no sessions; a query
// past the ceiling is refused all the same, so the answer to it never depends
// on whether the caller has anything to search.
func SearchWithin(dir, query string, ids []string, limit int) ([]Hit, error) {
	if err := CheckSearchQuery(query); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return search(dir, query, ids, limit)
}

// The ceiling on a search query. Each word becomes a phrase of the index's
// match and is then looked for again in every message of every hit to quote
// it (blocksFor), so the cost of one search grows with the words in it: a
// query of a few thousand words cost what thousands of searches cost, and
// every account can send one. A person looking for a conversation types a
// few words; a model's query is bounded the same way.
const (
	MaxSearchQueryRunes = 200
	MaxSearchTerms      = 16
)

// ErrSearchQueryTooLong is a query past the ceiling: a mistake of whoever
// sent it, to be answered as one.
var ErrSearchQueryTooLong = fmt.Errorf("the search query is too long: at most %d characters and %d words", MaxSearchQueryRunes, MaxSearchTerms)

// CheckSearchQuery is the ceiling on its own: ErrSearchQueryTooLong for a
// query past it, nil otherwise. A caller that has work to do before it
// searches — working out whose conversations are in scope — checks first.
func CheckSearchQuery(query string) error {
	query = strings.TrimSpace(query)
	if utf8.RuneCountInString(query) > MaxSearchQueryRunes || len(strings.Fields(query)) > MaxSearchTerms {
		return ErrSearchQueryTooLong
	}
	return nil
}

// search is Search, restricted to ids when ids is non-nil.
func search(dir, query string, ids []string, limit int) ([]Hit, error) {
	if err := CheckSearchQuery(query); err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if limit <= 0 {
		limit = 20
	}
	if dir == "" || query == "" {
		return nil, nil
	}
	var hits []Hit
	if withIndex(dir, func(db *sql.DB) (err error) {
		hits, err = searchIndexed(db, dir, query, ids, limit)
		return err
	}) {
		return hits, nil
	}
	// A failed indexed search is not a failed search; scan instead.
	return searchScan(dir, query, ids, limit)
}

// trigramRunes is the shortest word the index's trigram tokenizer can match.
const trigramRunes = 3

// searchIndexed answers from the index. Every word of the query must be in
// the conversation; how a word is looked for depends on its length. The
// trigram tokenizer matches nothing shorter than three runes, so a query made
// of such words ("第 1 节", "部署 失败", "v2 版") found nothing at all, and
// one with a single such word lost every hit. Short words are looked for
// with LIKE over title and text instead, beside a MATCH for the longer ones:
// slower than MATCH alone, but a MATCH, when there is one, narrows the rows
// the LIKEs read, and "样本" stays findable in bodies as well as titles.
// Where short words are in play, the conversations holding the words as
// typed come first: a word of one rune is in most long conversations.
//
// A non-nil ids restricts every form in SQL, ahead of ORDER BY and LIMIT; it
// travels as one JSON array so its length never meets SQLite's
// bound-parameter limit.
func searchIndexed(db *sql.DB, dir, query string, ids []string, limit int) ([]Hit, error) {
	var within string
	var scopeArgs []any
	if ids != nil {
		raw, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		within = ` AND s.sid IN (SELECT value FROM json_each(?))`
		scopeArgs = []any{string(raw)}
	}
	terms := strings.Fields(query)
	scan := func(rows *sql.Rows, qerr error) ([]Hit, error) {
		if qerr != nil {
			return nil, qerr
		}
		defer rows.Close()
		var out []Hit
		for rows.Next() {
			var h Hit
			var pinned, archived int
			if err := rows.Scan(&h.ID, &h.Path, &h.Title, &pinned, &archived, &h.Cwd, &h.Model,
				&h.Messages, &h.Created, &h.Updated, &h.Score); err != nil {
				return nil, err
			}
			h.Pinned = pinned != 0
			h.Archived = archived != 0
			h.Blocks = blocksFor(dir, h.ID, terms, maxHitBlocks)
			out = append(out, h)
		}
		return out, rows.Err()
	}
	var long, short []string
	for _, t := range terms {
		if utf8.RuneCountInString(t) < trigramRunes {
			short = append(short, t)
		} else {
			long = append(long, t)
		}
	}
	var conds []string
	var args []any
	if len(long) > 0 {
		// Phrase-quote each word so user input can never be parsed as FTS5
		// syntax — a bare NOT is a query error, and a bare * silently matches
		// everything.
		quoted := make([]string, len(long))
		for i, t := range long {
			quoted[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
		}
		conds = append(conds, `sessions_fts MATCH ?`)
		args = append(args, strings.Join(quoted, " "))
	}
	for _, t := range short {
		like := "%" + likeEscape(t) + "%"
		conds = append(conds, `(s.title LIKE ? ESCAPE '\' OR s.text LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	args = append(args, scopeArgs...)
	from, score, order := `sessions s`, `0.0`, `s.updated DESC`
	if len(long) > 0 {
		from, score, order = `sessions_fts f JOIN sessions s ON s.id = f.rowid`, `rank`, `rank`
	}
	if len(short) > 0 && len(terms) > 1 {
		phrase := "%" + likeEscape(strings.Join(terms, " ")) + "%"
		order = `(s.title LIKE ? ESCAPE '\' OR s.text LIKE ? ESCAPE '\') DESC, ` + order
		args = append(args, phrase, phrase)
	}
	return scan(db.Query(`SELECT s.sid, s.path, s.title, s.pinned, s.archived, s.cwd, s.model, s.messages, s.created, s.updated, `+score+`
		FROM `+from+`
		WHERE `+strings.Join(conds, " AND ")+within+`
		ORDER BY `+order+` LIMIT ?`, append(args, limit)...))
}

// matchBlocks quotes the stretches of one message's text where terms hit.
// Occurrences that fit inside a single window merge into one block — that is
// the sidebar's "one place" — while an occurrence past the window's end
// starts the next block. At most max blocks, nil when nothing matches.
func matchBlocks(text string, terms []string, max int) []Block {
	const before, window, tail = 30, 160, 12 // runes of context, block size, match overrun
	if max <= 0 {
		return nil
	}
	orig := []rune(text)
	low := strings.ToLower(text)
	if utf8.RuneCountInString(low) != len(orig) {
		// Case-folding changed the rune count (a handful of codepoints do
		// that): offsets computed on the lowered text would drift, and a
		// drifting anchor locates nothing.
		return nil
	}
	type span struct{ s, e int }
	var spans []span
	for _, term := range terms {
		lt := strings.ToLower(term)
		if lt == "" {
			continue
		}
		tn := utf8.RuneCountInString(lt)
		// Count only the newly scanned runes. Recounting the entire prefix
		// at every hit is quadratic for a frequent word in a long message.
		for off, runes := 0, 0; off < len(low); {
			i := strings.Index(low[off:], lt)
			if i < 0 {
				break
			}
			s := runes + utf8.RuneCountInString(low[off:off+i])
			spans = append(spans, span{s, s + tn})
			runes = s + tn
			off += i + len(lt)
		}
	}
	if len(spans) == 0 {
		return nil
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].s < spans[j].s })

	// Group into fixed windows: a match whose start falls inside the open
	// block's window joins it, anything later starts the next block. The
	// window is the membership test; the display end still grows past it to
	// keep the last match whole.
	type block struct{ start, end int }
	var groups []block
	for _, sp := range spans {
		if n := len(groups); n > 0 && sp.s < groups[n-1].start+window {
			if e := sp.e + tail; e > groups[n-1].end {
				groups[n-1].end = e
			}
			continue
		}
		start := sp.s - before
		if start < 0 {
			start = 0
		}
		groups = append(groups, block{start: start, end: start + window})
	}
	var out []Block
	for _, g := range groups {
		if len(out) >= max {
			break
		}
		if g.end > len(orig) {
			g.end = len(orig)
		}
		anchor := string(orig[g.start:g.end])
		disp := strings.Join(strings.Fields(anchor), " ")
		if g.start > 0 {
			disp = "…" + disp
		}
		if g.end < len(orig) {
			disp += "…"
		}
		out = append(out, Block{Text: disp, Anchor: anchor})
	}
	return out
}

// blocksFor quotes a session's matches message by message, so each block can
// lead back to where it was said. The texts come from a fresh read of the
// transcript — the index rows stay small, and the quote can never disagree
// with the file that served the hit.
func blocksFor(dir, sid string, terms []string, max int) []Block {
	sum, _, err := loadSummary(filepath.Join(dir, sid+".jsonl"))
	if err != nil {
		return nil
	}
	return quoteBlocks(sum.texts, terms, max)
}

// quoteBlocks quotes one conversation's matches, message by message. Where
// the words stand together as typed, those places are what is quoted;
// otherwise each word, wherever it is. Quoting every place of every word
// would lead with whatever came first: for "第 1 节", any "1".
func quoteBlocks(texts, terms []string, max int) []Block {
	quote := func(words []string) []Block {
		var out []Block
		for _, text := range texts {
			out = append(out, matchBlocks(text, words, max-len(out))...)
			if len(out) >= max {
				break
			}
		}
		return out
	}
	if len(terms) > 1 {
		if out := quote([]string{strings.Join(terms, " ")}); len(out) > 0 {
			return out
		}
	}
	return quote(terms)
}

// likeEscape neutralises LIKE's two metacharacters; % and _ in a query are
// content, not wildcards.
func likeEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	return strings.ReplaceAll(s, `_`, `\_`)
}

// searchScan is the no-index search: parse each transcript and look for every
// word in the same title and texts the index would hold, as the index does;
// the conversations holding the words as typed come first.
func searchScan(dir, query string, ids []string, limit int) ([]Hit, error) {
	entries, err := listDirEntries(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var allowed map[string]bool
	if ids != nil {
		allowed = make(map[string]bool, len(ids))
		for _, id := range ids {
			allowed[id] = true
		}
	}
	terms := strings.Fields(query)
	phrase := strings.ToLower(strings.Join(terms, " "))
	// Hits holding the words as typed, and hits holding them apart.
	var together, apart []Hit
	for _, e := range entries {
		if len(together) >= limit {
			break
		}
		if allowed != nil && !allowed[strings.TrimSuffix(e.name, ".jsonl")] {
			continue
		}
		sum, _, err := loadSummary(filepath.Join(dir, e.name))
		if err != nil {
			continue
		}
		title, text := strings.ToLower(sum.info.Title), strings.ToLower(sum.text)
		every := true
		for _, t := range terms {
			if lt := strings.ToLower(t); !strings.Contains(title, lt) && !strings.Contains(text, lt) {
				every = false
				break
			}
		}
		if !every {
			continue
		}
		hit := Hit{Info: sum.info, Blocks: quoteBlocks(sum.texts, terms, maxHitBlocks)}
		if len(terms) == 1 || strings.Contains(title, phrase) || strings.Contains(text, phrase) {
			together = append(together, hit)
		} else if len(apart) < limit {
			apart = append(apart, hit)
		}
	}
	out := append(together, apart...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// RebuildIndex throws the index away and rebuilds it from the transcripts,
// reporting how many sessions it indexed. The CLI surface for "the cache is
// wrong in a way healing cannot see" — which for a derived store is always
// also "delete it", the recovery every cache owes its users.
func RebuildIndex(dir string) (int, error) {
	path, off := indexEnvPath()
	if off {
		return 0, fmt.Errorf("session index disabled (POGO_SESSION_INDEX=off)")
	}
	if path == "" {
		path = filepath.Join(dir, IndexName)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			return 0, err
		}
	}

	entries, err := listDirEntries(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if !withIndex(dir, func(db *sql.DB) error {
		_, err := listIndexed(db, dir, entries)
		return err
	}) {
		return 0, fmt.Errorf("could not build session index at %s", path)
	}
	return len(entries), nil
}

// sortInfos is List's ordering, shared by the indexed and scanned paths so
// the two cannot disagree about what "newest" means: pinned sessions first,
// then newest path first (filenames begin with a UTC timestamp, so lexical
// order is chronological).
func sortInfos(out []Info) {
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return out[i].Path > out[j].Path
	})
}
