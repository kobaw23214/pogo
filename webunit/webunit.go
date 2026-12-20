// Package webunit keeps service units: the standing Web services of an
// account, with their source, every version of it, their settings and their
// secrets (docs/design/web-services.md 3.5, 3.6). It stores them, reads and
// writes the packages they travel in, and puts a version into use by giving
// package webservice a directory to run it from. It never talks to Docker, and
// nothing in it is reachable by an Agent: every call names the account it acts
// for, and a unit of another account is as good as missing.
package webunit

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/webservice"
)

// Error codes of this package, beside those webservice returns. Errors are
// *webservice.Error, so that a caller answers both the same way; Details never
// holds the value of a secret.
const (
	CodeNotFound            = "NOT_FOUND"
	CodeInvalidArgument     = "INVALID_ARGUMENT"
	CodeInvalidSettings     = "INVALID_SETTINGS"
	CodeQuotaExceeded       = "QUOTA_EXCEEDED"
	CodeStorageQuota        = "STORAGE_QUOTA_EXCEEDED"
	CodeProfileUnavailable  = "PROFILE_UNAVAILABLE"
	CodePackageTooLarge     = "PACKAGE_TOO_LARGE"
	CodePackageRejected     = "PACKAGE_REJECTED" // Details["problems"] lists one reason per file
	CodeImportExpired       = "IMPORT_EXPIRED"
	CodeImportBusy          = "IMPORT_BUSY"
	CodeUploadInterrupted   = "UPLOAD_INTERRUPTED"
	CodeNotAnUpdate         = "NOT_AN_UPDATE"
	CodeVersionStale        = "VERSION_STALE" // Details: base, latest, their labels, changed; base_kept where the base keeps only its record or name. The workspace path (staleCopy) says based_on… for base… and adds conflicts, omitted
	CodeNoChanges           = "NO_CHANGES"
	CodeNoSource            = "NO_SOURCE"
	CodeUnitDeleting        = "UNIT_DELETING"
	CodeUnitBusy            = "UNIT_BUSY"
	CodeSecretsUnavailable  = "SECRETS_UNAVAILABLE"
	CodeSecretInSource      = "SECRET_IN_SOURCE" // Details["files"], Details["secrets"]: names only
	CodeDeliveryUnavailable = "DELIVERY_UNAVAILABLE"
	CodeUnitsUnavailable    = "UNITS_UNAVAILABLE"
	CodeStoreDamaged        = "STORE_DAMAGED"
)

// Limits bound what an account can keep. Zero fields take the defaults.
type Limits struct {
	// PackageBytes is the size of an uploaded package, UnpackedBytes and Files
	// what it may unpack to.
	PackageBytes  int64
	UnpackedBytes int64
	Files         int
	// OwnerBytes is how much distinct source one account may keep, all its
	// units and versions together.
	OwnerBytes int64
}

// DefaultLimits are the design's: 200 MB packed, 1 GB and 20000 files
// unpacked. How many versions of a unit are kept whole is not a limit
// (records.go).
func DefaultLimits() Limits {
	return Limits{PackageBytes: 200 << 20, UnpackedBytes: 1 << 30, Files: 20000, OwnerBytes: 10 << 30}
}

func (l Limits) filled() Limits {
	d := DefaultLimits()
	if l.PackageBytes <= 0 {
		l.PackageBytes = d.PackageBytes
	}
	if l.UnpackedBytes <= 0 {
		l.UnpackedBytes = d.UnpackedBytes
	}
	if l.Files <= 0 {
		l.Files = d.Files
	}
	if l.OwnerBytes <= 0 {
		l.OwnerBytes = d.OwnerBytes
	}
	return l
}

// LimitsFromEnv reads the deployment's limits; a variable that is unset or
// does not parse keeps the default.
func LimitsFromEnv() Limits {
	number := func(name string) int64 {
		n, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(name)), 10, 64)
		if err != nil || n <= 0 || n > 1<<24 {
			return 0
		}
		return n
	}
	return Limits{
		PackageBytes:  number("POGO_WEB_UNITS_PACKAGE_MIB") << 20,
		UnpackedBytes: number("POGO_WEB_UNITS_UNPACKED_MIB") << 20,
		Files:         int(number("POGO_WEB_UNITS_FILES")),
		OwnerBytes:    number("POGO_WEB_UNITS_ACCOUNT_MIB") << 20,
	}.filled()
}

// Problem is one reason a package cannot be imported, or one thing about it
// that works differently from what it says.
type Problem struct {
	Code    string `json:"code"`
	File    string `json:"file,omitempty"`
	Message string `json:"message"`
	Limit   int64  `json:"limit,omitempty"`
}

func fail(code, message string) *webservice.Error {
	return &webservice.Error{Code: code, Message: message}
}

func failWith(code, message string, details map[string]any) *webservice.Error {
	return &webservice.Error{Code: code, Message: message, Details: details}
}

func notFound() *webservice.Error { return fail(CodeNotFound, "service not found") }

// asError is an error as it may leave the host: a typed one as it is, anything
// else without its text, which can hold a path or worse.
// codeOf is the code of a refusal, empty for any other error.
func codeOf(err error) string {
	var e *webservice.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Refusal is an error as it may be told outside the host: one that is not a
// refusal holds paths and statements, and becomes one that says nothing.
func Refusal(err error) error { return asError(err) }

func asError(err error) *webservice.Error {
	var e *webservice.Error
	if errors.As(err, &e) {
		copied := *e
		return &copied
	}
	return &webservice.Error{Code: CodeUnitsUnavailable, Message: "the service store could not complete the request", Retryable: true}
}

// Prefix begins the ID of every unit, which no service of a conversation's has.
const Prefix = "wu_"

func randomID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b[:])
}

// cleanName is a display name as it is stored; the rules are the ones
// webservice applies to a website's.
func cleanName(name string) (string, error) {
	for _, c := range name {
		if unicode.IsControl(c) || c == ' ' || c == ' ' {
			return "", fail(CodeInvalidArgument, "a service name cannot contain line breaks or control characters")
		}
	}
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); !utf8.ValidString(name) || n < 1 || n > 80 {
		return "", fail(CodeInvalidArgument, "a service name must contain 1–80 characters")
	}
	return name, nil
}

// noteRunes is how long a note may be.
const noteRunes = 1000

// cleanNote is a version's note as it is stored.
func cleanNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if !utf8.ValidString(note) || utf8.RuneCountInString(note) > noteRunes || strings.ContainsRune(note, 0) {
		return "", fail(CodeInvalidArgument, "a version note must be text of at most 1000 characters")
	}
	return note, nil
}

// asNote is a text as a note, as much of it as one can hold.
func asNote(text string) string {
	text = strings.TrimSpace(strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), ""))
	if runes := []rune(text); len(runes) > noteRunes {
		text = string(runes[:noteRunes-1]) + "…"
	}
	return text
}

// slotName is the name the service's record gets. It never changes: the unit's
// display name is what a person sees.
func slotName(from string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(from) {
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9':
			b.WriteRune(c)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	slot := strings.Trim(b.String(), "-")
	if slot == "" {
		return "service"
	}
	return slot
}

func stamp(t time.Time) int64 { return t.UTC().UnixMilli() }

func unstamp(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
