package webunit

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// The values of secrets are encrypted one by one with AES-256-GCM. The key is
// 32 random bytes in a file of the website manager's private directory, which
// is other storage than the database: neither alone says anything. Each value
// is bound to its account, unit and name, so one row's value cannot be moved
// to another, and remembers which key it was sealed with, so that a lost key
// is told apart from a damaged value. A value leaves this package only in the
// answer to ServiceSecrets, which the manager hands to the runner for one
// start, and in the search for it in source that is about to be exported.

const maxSecretBytes = 64 << 10

type sealer struct {
	path string
	mu   sync.Mutex
	key  []byte
	id   string
}

var errNoKey = errors.New("the key of the secrets is missing")

// load reads the key, or with create makes one if there is none. A file that
// is there but is not a key is never replaced.
func (k *sealer) load(create bool) (cipher.AEAD, string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key == nil {
		key, err := readKey(k.path)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = writeKey(k.path); err == nil {
				key, err = readKey(k.path)
			}
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", errNoKey
		}
		if err != nil {
			return nil, "", err
		}
		sum := sha256.Sum256(append([]byte("pogo web unit key\x00"), key...))
		k.key, k.id = key, hex.EncodeToString(sum[:8])
	}
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, "", err
	}
	aead, err := cipher.NewGCM(block)
	return aead, k.id, err
}

func readKey(name string) ([]byte, error) {
	if !filepath.IsAbs(name) {
		return nil, errNoKey
	}
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1024 {
		return nil, errors.New("the key of the secrets is not a key file")
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("the key of the secrets is not a key file")
	}
	return key, nil
}

// writeKey makes a key file, whole or not at all, and never over another.
func writeKey(name string) error {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	dir := filepath.Dir(name)
	f, err := os.CreateTemp(dir, ".key-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(hex.EncodeToString(key) + "\n")
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Unlike a rename, a second name never replaces a file that is there.
	if err = os.Link(f.Name(), name); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return syncDir(dir)
}

// place binds a sealed value to where it belongs.
func place(owner, unit, name string) []byte {
	return []byte("pogo web unit secret\x00" + owner + "\x00" + unit + "\x00" + name)
}

func (k *sealer) seal(owner, unit, name, value string) (id string, sealed []byte, err error) {
	aead, id, err := k.load(true)
	if err != nil {
		return "", nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", nil, err
	}
	return id, aead.Seal(nonce, nonce, []byte(value), place(owner, unit, name)), nil
}

func (k *sealer) open(owner, unit, name, id string, sealed []byte) (string, error) {
	aead, current, err := k.load(false)
	if err != nil {
		return "", err
	}
	if id != current || len(sealed) < aead.NonceSize() {
		return "", errNoKey
	}
	value, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], place(owner, unit, name))
	if err != nil {
		return "", errors.New("a stored secret is damaged")
	}
	return string(value), nil
}

// Secret is a secret as anyone may see it: its name and whether it has a value.
type Secret struct {
	Name string `json:"name"`
	Set  bool   `json:"set"`
	// Declared reports that the manifest of the version in use names it.
	Declared bool `json:"declared"`
	// Lost is set when there is a value that cannot be read: the key it was
	// encrypted with is gone. It has to be filled in again.
	Lost      bool      `json:"lost,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

func checkSecret(name, value string) error {
	switch {
	case !envName.MatchString(name):
		return fail(CodeInvalidArgument, "a secret's name must be letters, digits and underscores, not starting with a digit")
	case reservedEnv(name):
		return fail(CodeInvalidArgument, name+" is set by the platform and cannot be a secret")
	case value == "":
		return fail(CodeInvalidArgument, "the secret has no value; delete it instead")
	case len(value) > maxSecretBytes || strings.ContainsRune(value, 0) || !utf8.ValidString(value):
		return fail(CodeInvalidArgument, "the value of a secret must be text of at most 64 KiB")
	}
	return nil
}

// putSecret stores a value. It is the last time anyone but the process that
// gets it sees it.
func (s *Store) putSecret(ctx context.Context, u Unit, name, value, by string) error {
	if err := checkSecret(name, value); err != nil {
		return err
	}
	id, sealed, err := s.keys.seal(u.Owner, u.ID, name, value)
	if err != nil {
		return keyError(err)
	}
	now := s.now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		var others int
		if err := tx.QueryRow("SELECT count(*) FROM secrets WHERE unit=? AND name<>?", u.ID, name).Scan(&others); err != nil {
			return err
		}
		if others >= maxSecrets {
			return failWith(CodeInvalidArgument, "a service can have at most "+strconv.Itoa(maxSecrets)+" secrets", map[string]any{"limit": maxSecrets})
		}
		if _, err := tx.Exec("INSERT INTO secrets(unit,name,key_id,sealed,updated_at,updated_by) VALUES(?,?,?,?,?,?) ON CONFLICT(unit,name) DO UPDATE SET key_id=excluded.key_id, sealed=excluded.sealed, updated_at=excluded.updated_at, updated_by=excluded.updated_by", u.ID, name, id, sealed, stamp(now), by); err != nil {
			return err
		}
		return audit(tx, now, u.Owner, u.ID, by, "secret-set", name)
	})
}

func (s *Store) deleteSecret(ctx context.Context, u Unit, name, by string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.Exec("DELETE FROM secrets WHERE unit=? AND name=?", u.ID, name)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, fail(CodeNotFound, "this service has no such secret"))
		}
		return audit(tx, s.now(), u.Owner, u.ID, by, "secret-deleted", name)
	})
}

// secrets lists the secrets of a unit that have a value, by name.
func (s *Store) secrets(ctx context.Context, u Unit) ([]Secret, error) {
	_, current, keyErr := s.keys.load(false)
	rows, err := s.db.QueryContext(ctx, "SELECT name,key_id,updated_at,updated_by FROM secrets WHERE unit=? ORDER BY name", u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	secrets := []Secret{}
	for rows.Next() {
		var secret Secret
		var id string
		var updated int64
		if err = rows.Scan(&secret.Name, &id, &updated, &secret.UpdatedBy); err != nil {
			return nil, err
		}
		secret.Set, secret.UpdatedAt = true, unstamp(updated)
		secret.Lost = keyErr != nil || id != current
		secrets = append(secrets, secret)
	}
	return secrets, rows.Err()
}

// values reads the values of a unit's secrets: those named, or all of them.
// One that cannot be read is an error that names it.
func (s *Store) values(ctx context.Context, owner, unit string, names []string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT s.name,s.key_id,s.sealed FROM secrets s JOIN units u ON u.id=s.unit WHERE u.id=? AND u.owner=?", unit, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]string{}
	for rows.Next() {
		var name, id string
		var sealed []byte
		if err = rows.Scan(&name, &id, &sealed); err != nil {
			return nil, err
		}
		if names != nil && !slices.Contains(names, name) {
			continue
		}
		value, err := s.keys.open(owner, unit, name, id, sealed)
		if err != nil {
			return nil, fmt.Errorf("secret %s: %w", name, err)
		}
		values[name] = value
	}
	return values, rows.Err()
}

// ServiceSecrets is the manager's way to a service's secrets, for one start.
// A conversation's website has none here.
func (s *Store) ServiceSecrets(ctx context.Context, request webservice.SecretRequest) (map[string]string, error) {
	if request.Unit == "" {
		return nil, nil
	}
	names := request.Names
	if names == nil {
		names = []string{}
	}
	return s.values(ctx, request.Owner, request.Unit, names)
}

func keyError(err error) error {
	if err == nil {
		return nil
	}
	return &webservice.Error{Code: CodeSecretsUnavailable, Message: "the secrets cannot be read or written on this deployment; an administrator has to look at the key file", Retryable: true}
}

// Unavailable stands in for a store that could not be opened: a service that
// declares secrets is not started without them.
type Unavailable struct{ Err error }

// ServiceSecrets always fails for a service that declares any.
func (u Unavailable) ServiceSecrets(_ context.Context, request webservice.SecretRequest) (map[string]string, error) {
	if request.Unit == "" || len(request.Names) == 0 {
		return nil, nil
	}
	return nil, errors.New("the service store is not available")
}

var (
	_ webservice.SecretSource = (*Store)(nil)
	_ webservice.SecretSource = Unavailable{}
)
