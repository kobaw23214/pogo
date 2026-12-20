// Package webdeps is how the main process manages the dependency proxy of Web
// services: the types of its management interface and a client for it. The
// proxy is cmd/pogo-web-deps, and what it does is in internal/webdeps.
//
// Builds talk to another listener of the proxy, which manages nothing.
package webdeps

import "time"

// A Kind is one of the four kinds of repositories.
type Kind string

const (
	Maven Kind = "maven"
	Go    Kind = "go"
	PyPI  Kind = "pypi"
	NPM   Kind = "npm"
)

// Kinds are all of them, in the order the settings page has them in.
var Kinds = []Kind{Maven, Go, PyPI, NPM}

// State is what an administrator sees of the proxy.
type State struct {
	Repositories []Repository `json:"repositories"` // one of each kind, in the order of Kinds
	Cache        CacheUsage   `json:"cache"`
	// Features are what this proxy does beyond what every version does. An
	// older one ignores options that it does not know of.
	Features []string `json:"features,omitempty"`
	// Review is the import that waits for an administrator's choices, without
	// its files.
	Review *Review `json:"review,omitempty"`
	// Seeds are the exports that the installation came with, which the proxy
	// imports into the base library when it starts; nil without a seed
	// directory.
	Seeds []Seed `json:"seeds,omitempty"`
}

// A Seed is an export that an installation came with (an offline bundle's
// managed-web/deps-seed/), for the base library.
type Seed struct {
	Name   string        `json:"name"`
	Bytes  int64         `json:"bytes"`
	SHA256 string        `json:"sha256,omitempty"`
	State  string        `json:"state"` // a Seed* value
	At     time.Time     `json:"at,omitzero"`
	Result *ImportResult `json:"result,omitempty"`
	Error  string        `json:"error,omitempty"`
	// Code: of the refusal, where the import was refused (CodeInvalidArchive,
	// CodeCacheLimit).
	Code string `json:"code,omitempty"`
	// Gone: it was imported, and the file is not there any more; what it
	// brought stays.
	Gone bool `json:"gone,omitempty"`
}

// Seed.State values.
const (
	SeedPending   = "pending"   // to be imported, after the one that is
	SeedImporting = "importing" // being imported
	SeedDone      = "done"
	SeedFailed    = "failed"
	SeedNew       = "new" // came after the proxy started: imported when it starts again
)

// A Fill gets what was missing elsewhere, from the repositories that this proxy
// can reach, and keeps a list of it to take there as one archive: what builds
// of a proxy without a network did not get (the list of misses that the app
// makes of Problems), and what the lock files and Maven projects of a project
// name. One fill goes on at a time; it is in memory only.
type Fill struct {
	ID       string    `json:"id"`
	State    string    `json:"state"` // FillRunning, FillDone or FillStopped
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Target   Target    `json:"target"`
	// Found: the things that it is to get so far; following Maven's projects
	// and PyPI's pages finds more while it goes on.
	Found   int   `json:"found"`
	Done    int   `json:"done"`
	Fetched int   `json:"fetched"` // got from a repository
	Present int   `json:"present"` // were there already
	Failed  int   `json:"failed"`
	Bytes   int64 `json:"bytes"` // of what was got
	// Retried: the things that broke off on their way, were not answered in
	// time or could not be connected to, and were asked for once more before
	// the fill ended (checksums are not counted, as nowhere). What came then
	// is no failure.
	Retried int `json:"retried,omitempty"`
	// Entries: of the cache, what an export of the fill has.
	Entries int `json:"entries"`
	// Failures: the first MaxFillFailures of them.
	Failures []FillFailure `json:"failures,omitempty"`
	// Kinds: of each kind, how many of the entries an export of it has.
	Kinds []KindCount `json:"kinds,omitempty"`
	// Current: some of what is being got now.
	Current []string `json:"current,omitempty"`
	// Sources: what it was made of, as the plan said.
	Sources []FillSource `json:"sources,omitempty"`
}

// Fill.State values.
const (
	FillRunning = "running"
	FillDone    = "done"
	FillStopped = "stopped"
)

const (
	MaxFillFailures = 200
	MaxFillFiles    = 50
	MaxFillBytes    = 32 << 20 // of all files of a request
)

// A FillFailure is something that was not got, and why: a Problem's code.
type FillFailure struct {
	Kind    Kind   `json:"kind"`
	Path    string `json:"path"` // as a build asks for it
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Target is the machine that what is got is for: it decides which of npm's
// packages for one platform, and which of PyPI's wheels, are taken.
type Target struct {
	OS   string `json:"os"`   // linux
	Arch string `json:"arch"` // amd64 or arm64
	// Python: "3.11" takes the wheels that it can use; empty takes those of
	// every version.
	Python string `json:"python,omitempty"`
}

// FillRequest is the files that a fill is made of: lists of misses, lock files
// (package-lock.json, pnpm-lock.yaml, go.sum, requirements.txt with versions)
// and Maven's pom.xml.
type FillRequest struct {
	Files  []FillFile `json:"files"`
	Target Target     `json:"target"`
}

type FillFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// FillPlan is what the files of a request come to, before anything is got.
type FillPlan struct {
	Sources []FillSource `json:"sources"`
	// Things: what is to be got to begin with, of each kind.
	Things []KindCount `json:"things"`
	// Unreachable: the kinds that the plan has and that have no repository
	// here, so that nothing of them can be got.
	Unreachable []Kind `json:"unreachable,omitempty"`
}

type KindCount struct {
	Kind  Kind `json:"kind"`
	Count int  `json:"count"`
}

// A FillSource is one file of a request, as it was understood.
type FillSource struct {
	Name string `json:"name"`
	Form string `json:"form"` // one of the FillForm values
	Kind Kind   `json:"kind,omitempty"`
	// Things: of it, what is to be got to begin with.
	Things int `json:"things"`
	// About: a project's coordinates, as groupId:artifactId:version.
	About string `json:"about,omitempty"`
	// Skipped: what of it cannot be used, and why; the first few.
	Skipped      []FillSkip `json:"skipped,omitempty"`
	SkippedCount int        `json:"skipped_count,omitempty"`
	// SkippedBy: of each reason, how many were skipped, in the order they came
	// first; those for another platform last.
	SkippedBy []FillSkipCount `json:"skipped_by,omitempty"`
	// Target: of a list of misses, the machine that it was made on, as far as
	// the list says: its platform, and the Python of its builds where it has
	// one. A fill for it is for that machine.
	Target *Target `json:"target,omitempty"`
}

// FillSource.Form values.
const (
	FormMissing      = "missing"      // the app's list of misses
	FormPackageLock  = "package-lock" // npm
	FormPNPMLock     = "pnpm-lock"    // npm, as pnpm 9 and later have it (lock files of version 9)
	FormPNPMLock6    = "pnpm-lock-6"  // pnpm 8's (version 6): what it names is got; builds read it once pnpm 9 has made it of version 9
	FormGoSum        = "go-sum"
	FormRequirements = "requirements" // PyPI, with versions
	FormPOM          = "pom"          // a Maven project, followed down
	FormUnknown      = "unknown"
)

// A FillSkip is a line, or a thing, of a file that cannot be used.
type FillSkip struct {
	What string `json:"what"`
	// Why: FillSkip* values.
	Why string `json:"why"`
}

// A FillSkipCount is how many of a file's lines or things were skipped for one
// reason.
type FillSkipCount struct {
	Why   string `json:"why"`
	Count int    `json:"count"`
}

// FillSkip.Why values.
const (
	SkipNoVersion  = "no-version"   // PyPI: no == version; npm and PyPI misses: a name without a version
	SkipNotHere    = "not-registry" // npm: from git, a folder or a link, not from a registry
	SkipPlatform   = "platform"     // npm: for another platform
	SkipTarballURL = "tarball-url"  // pnpm: the lock file has the address to download it from, which pnpm goes to rather than to the proxy
	SkipUnread     = "unreadable"   // not a line that is understood
	SkipSnapshot   = "snapshot"     // Maven: a SNAPSHOT or a range of versions
)

// State.Features values.
const (
	// FeatureBaseLibrary: imports into the base library, and scopes of exports
	// and of cleaning.
	FeatureBaseLibrary = "base-library"
	// FeatureImportReview: ConflictsReview.
	FeatureImportReview = "import-review"
	// FeatureFill: fills.
	FeatureFill = "fill"
	// FeatureLocalRepositories: imports of local repositories (LocalSummary)
	// besides exports, of tar files that may be gzipped, ImportOptions.Summary
	// and ReviewChoices.Base.
	FeatureLocalRepositories = "local-repositories"
	// FeatureVersions: VersionsRequest.
	FeatureVersions = "versions"
	// FeatureImportSummary: ImportOptions.Summary of any import, an export as
	// well as a local repository, with Review.Fits and CacheUsage.LimitEntries.
	FeatureImportSummary = "import-summary"
)

// A VersionsRequest asks which versions of some packages builds get whole from
// the cache and the base library, also without a repository: what a build that
// missed one of them could take instead. Of each package nothing is told but
// its versions.
type VersionsRequest struct {
	Packages []PackageQuery `json:"packages"` // up to MaxVersionQueries
	// Target: which of PyPI's files a build can install. Left out are the
	// proxy's own machine, which builds run on, and any Python.
	Target Target `json:"target,omitzero"`
}

// A PackageQuery names a package by its name, or by what a build asked for of
// it.
type PackageQuery struct {
	Kind Kind `json:"kind"`
	// Name as the kind names packages: groupId:artifactId of Maven, a module's
	// path of Go, a project's name of PyPI, a package's of npm.
	Name string `json:"name,omitempty"`
	// Path: or what a build asked for, as a Problem's Path has it.
	Path string `json:"path,omitempty"`
}

// Versions answer a VersionsRequest, a PackageVersions of each query in their
// order.
type Versions struct {
	Packages []PackageVersions `json:"packages"`
}

// PackageVersions are the versions of a package that builds get whole here.
type PackageVersions struct {
	Kind Kind `json:"kind"`
	// Name: as the kind names it; empty where the query names nothing that the
	// kind has.
	Name string `json:"name,omitempty"`
	// Version: of a query by path, the version that the path is of, if any.
	Version string `json:"version,omitempty"`
	// Versions: releases before pre-releases, each the newest first; up to
	// MaxVersionsListed.
	Versions []AvailableVersion `json:"versions"`
	More     int                `json:"more,omitempty"` // that are not listed
}

// An AvailableVersion is one that a build gets whole: of Maven its pom and its
// jar (of an artifact that has no jar, its pom), of Go its .mod and its .zip, of
// PyPI a file, of npm its file and a document that names it.
type AvailableVersion struct {
	Version string `json:"version"`
	// Base: what a build takes of it is in the base library, where nothing
	// removes it to make room.
	Base bool `json:"base,omitempty"`
	// Elsewhere: none of its files is for the target, so that pip leaves it
	// out (PyPI only).
	Elsewhere bool `json:"elsewhere,omitempty"`
}

const (
	MaxVersionQueries = 50
	MaxVersionsListed = 50
)

// A Repository is where the dependencies of one kind come from. Without a URL
// builds get what is in the cache and nothing else.
type Repository struct {
	Kind Kind   `json:"kind"`
	URL  string `json:"url"`
	// FileHosts are the other hosts that this repository keeps files on, as
	// "host" or "host:port". Addresses and redirects that lead anywhere else
	// are not followed.
	FileHosts []string `json:"file_hosts"`
	// AllowPrivate lets the repository be on the internal network, and lets it
	// be plain http.
	AllowPrivate bool `json:"allow_private"`
	// SumDB is the address of Go's checksum database, such as
	// https://sum.golang.org. It is only for Go.
	SumDB     string        `json:"sumdb,omitempty"`
	Account   AccountStatus `json:"account"`
	UpdatedAt time.Time     `json:"updated_at,omitzero"`
	// Check is the last connection test since the settings were saved, and
	// LastProblem what last went wrong since then when a build asked.
	Check       *Check   `json:"check,omitempty"`
	LastProblem *Problem `json:"last_problem,omitempty"`
}

// AccountStatus is all that is ever said about a saved account.
type AccountStatus struct {
	Saved bool   `json:"saved"`
	Type  string `json:"type,omitempty"` // AccountBasic or AccountBearer
}

// RepositorySettings replace the settings of one kind of repositories.
type RepositorySettings struct {
	URL          string   `json:"url"` // empty: none
	FileHosts    []string `json:"file_hosts,omitempty"`
	AllowPrivate bool     `json:"allow_private,omitempty"`
	SumDB        string   `json:"sumdb,omitempty"`
	// Account is the new account, or one of type AccountNone for none. Nil
	// leaves the saved one, which is possible as long as the settings name the
	// same scheme, host and port: an account is not sent anywhere else than
	// where it was entered for.
	Account *Account `json:"account,omitempty"`
}

const (
	AccountNone   = "none"
	AccountBasic  = "basic"  // a user name and a password
	AccountBearer = "bearer" // a token
)

// An Account goes to the proxy and never comes back from it.
type Account struct {
	Type     string `json:"type"`
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret,omitempty"` // the password or the token
}

// TestRequest asks whether a repository answers.
type TestRequest struct {
	// Settings are tested without being saved; nil tests the saved ones. An
	// Account of nil stands for the saved one, as it does when saving.
	Settings *RepositorySettings `json:"settings,omitempty"`
}

// A Check is the outcome of a connection test.
type Check struct {
	At           time.Time `json:"at"`
	OK           bool      `json:"ok"` // it is a repository of the kind, and its files can be got
	Code         string    `json:"code"`
	Message      string    `json:"message"`
	Milliseconds int64     `json:"milliseconds"`
	Host         string    `json:"host,omitempty"`   // that the code is about
	Status       int       `json:"status,omitempty"` // that it answered with
	// MissingHosts are hosts that files are on and that FileHosts lacks.
	MissingHosts []string `json:"missing_hosts,omitempty"`
}

// Check.Code values.
const (
	CheckOK            = "ok"
	CheckAnswers       = "answers"        // it answers, but has not got what most have: OK if it is one all the same, else that is not sure
	CheckNotFound      = "not-found"      // nothing is at the address
	CheckUnauthorized  = "unauthorized"   // the account is wrong, or one is needed
	CheckFileHost      = "file-host"      // MissingHosts
	CheckAddress       = "address"        // a name or an address that is not allowed
	CheckDNS           = "dns"            // the name is unknown
	CheckTimeout       = "timeout"        // no answer in time
	CheckUnreachable   = "unreachable"    // no connection
	CheckTLS           = "tls"            // no trusted certificate
	CheckNotRepository = "not-repository" // something else is at the address
	CheckError         = "error"          // any other answer
	CheckNotConfigured = "not-configured" // there is no address to test
)

// CacheUsage says what the cache holds.
type CacheUsage struct {
	Bytes      int64       `json:"bytes"`
	LimitBytes int64       `json:"limit_bytes"`
	Entries    int         `json:"entries"`
	Kinds      []KindUsage `json:"kinds"` // in the order of Kinds
	// The base library is a part of it that nothing removes to make room, and
	// that the limit is not about: the limit is of what else there is. A proxy
	// without a base library leaves these out.
	BaseBytes   int64 `json:"base_bytes,omitempty"`
	BaseEntries int   `json:"base_entries,omitempty"`
	// Counting: the proxy has just started and has not seen all of it yet.
	Counting bool `json:"counting,omitempty"`
	// LimitEntries: how many entries the cache and the base library have
	// together at most. A proxy without FeatureImportSummary leaves it out.
	LimitEntries int `json:"limit_entries,omitempty"`
}

// KindUsage is the part of one kind. The same content under two names takes
// its place once, so that these may add up to more than CacheUsage.Bytes.
type KindUsage struct {
	Kind        Kind  `json:"kind"`
	Bytes       int64 `json:"bytes"`
	Entries     int   `json:"entries"`
	BaseBytes   int64 `json:"base_bytes,omitempty"`
	BaseEntries int   `json:"base_entries,omitempty"`
}

// Scopes of the cache, for cleaning and exporting.
const (
	ScopeCache = "cache" // what is not in the base library
	ScopeBase  = "base"  // the base library
	ScopeAll   = "all"
)

// CleanRequest says what to remove from the cache: without any field
// everything, otherwise what all of its fields apply to.
type CleanRequest struct {
	Kinds []Kind `json:"kinds,omitempty"`
	// UnusedSeconds: only what no build has asked for in that time.
	UnusedSeconds int64 `json:"unused_seconds,omitempty"`
	// Scope: ScopeCache when empty, so that the base library is only cleaned
	// when that is asked for.
	Scope string `json:"scope,omitempty"`
}

type CleanResult struct {
	Entries int   `json:"entries"`
	Bytes   int64 `json:"bytes"`
}

// ImportResult says what became of the things in an exported cache.
type ImportResult struct {
	Added   int   `json:"added"`
	Present int   `json:"present"` // were there already, or something newer was
	Kept    int   `json:"kept"`    // are different here, and stayed as they are here
	Bytes   int64 `json:"bytes"`   // that the cache has grown by
	// Took: files that are different here, which the import's took the place of.
	Took int `json:"took,omitempty"`
	// Merged: lists of versions that now have the versions of both: those of
	// the base library, and those that a local repository brought.
	Merged int `json:"merged,omitempty"`
	// Base: of the import's entries, how many are in the base library now.
	Base int `json:"base,omitempty"`
	// Review: nothing has been taken yet. The import waits for an
	// administrator's choices (ConflictsReview, ImportOptions.Summary).
	Review *Review `json:"review,omitempty"`
	// Local: what was made of a local repository; nil for an export.
	Local *LocalSummary `json:"local,omitempty"`
}

// A LocalSummary is what an import made of a local repository: an archive
// (tar, or tar.gz) of a folder that a build tool fills, which is not an export
// of a proxy. What it is is known by what it has, not by its name.
//
//	Maven   ~/.m2/repository: the files of releases, at the places that their
//	        coordinates make, and their checksums
//	Go      $GOMODCACHE/cache/download: of each module and version its .info,
//	        .mod and .zip; the list of a module's versions is made of those
//	Python  wheels and source archives in any folders (pip download -d): a
//	        project's page is made of its files, with their sha256
//
// Where in the archive a repository is, is known by what its files say (the
// groupId of a pom, the module of a go.mod), so that a folder above it may be
// in the archive as well. npm's cache is by content, and is not read: npm's
// packages come with a fill of package-lock.json.
type LocalSummary struct {
	// Forms: what was found, in the order of Kinds; each kind once.
	Forms []LocalForm `json:"forms"`
	// Made: lists of versions that were made of what it has (of each Go module,
	// and each Python project), which builds find versions by.
	Made int `json:"made,omitempty"`
	// Skipped: the files that are left out, by why, in the order of
	// LocalSkips.
	Skipped []LocalSkip `json:"skipped,omitempty"`
}

// A LocalForm is the local repository of one kind that an archive has.
type LocalForm struct {
	Kind  Kind   `json:"kind"`
	Form  string `json:"form"`  // LocalMaven, LocalGo or LocalPython
	Files int    `json:"files"` // that are taken
	Bytes int64  `json:"bytes"` // of those
	// Root: the folder of the archive that it is in, "" at the top. With more
	// than one, the one that most of it is in.
	Root string `json:"root,omitempty"`
}

// LocalForm.Form values.
const (
	LocalMaven  = "maven-repository"
	LocalGo     = "go-download-cache"
	LocalPython = "python-packages"
)

// A LocalSkip is the files of an archive that are left out for one reason.
type LocalSkip struct {
	Why   string `json:"why"` // a LocalSkip* value
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
	// Examples: the first MaxLocalExamples of them, as their paths in the
	// archive.
	Examples []string `json:"examples,omitempty"`
}

// LocalSkip.Why values.
const (
	LocalSkipSnapshot = "snapshot" // Maven's SNAPSHOT versions, which change
	// LocalSkipRecords: what Maven and Go keep about their own downloads
	// (_remote.repositories, *.lastUpdated, resolver-status.properties, the
	// maven-metadata*.xml of a local repository, *.ziphash).
	LocalSkipRecords = "records"
	LocalSkipPartial = "partial" // what was not downloaded in full, and locks (*.part, *.lock, *.partial, *.tmp)
	LocalSkipSumDB   = "sumdb"   // Go's checksum database
	LocalSkipNPM     = "npm-cache"
	// LocalSkipOutside: Maven's or Go's files that are not in a folder of the
	// repository that was found.
	LocalSkipOutside = "outside"
	LocalSkipTwice   = "duplicate" // a file that is in the archive twice: the first is taken
	LocalSkipSystem  = "system"    // .DS_Store, ._* and the like
	LocalSkipUnknown = "unknown"
)

// LocalSkips are the reasons in the order that a summary has them.
var LocalSkips = []string{LocalSkipSnapshot, LocalSkipRecords, LocalSkipPartial, LocalSkipSumDB, LocalSkipNPM, LocalSkipOutside, LocalSkipTwice, LocalSkipSystem, LocalSkipUnknown}

const MaxLocalExamples = 3

// Details["why"] of a refusal with CodeInvalidArchive, where it says more.
const (
	ArchiveUnknown  = "unknown"   // neither an export nor a local repository
	ArchiveNPMCache = "npm-cache" // npm's cache, which cannot be imported
	// ArchiveLink: it has a link, or something else that is not a plain file
	// (Details["path"]).
	ArchiveLink = "link"
	ArchivePath = "path" // a path that leads outside of it (Details["path"])
	// ArchiveMembers: it has more files and folders than are read
	// (Details["most"]).
	ArchiveMembers = "members"
)

// A Review is an import that waits until an administrator has chosen, of each
// file that is here with other content, which stays. Only one waits at a time,
// and no other import is taken meanwhile. It goes when the proxy restarts, and
// after ReviewFor.
type Review struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	Base    bool      `json:"base"`    // into the base library
	Entries int       `json:"entries"` // that the import has
	Bytes   int64     `json:"bytes"`   // of its content
	New     int       `json:"new"`     // entries that are not here
	Same    int       `json:"same"`    // that are here as they are in the import
	// Documents: lists of versions and the like that are here with other
	// content. They are taken as without a review: of the base library, and of
	// a local repository, the versions of both; otherwise the newer.
	Documents int `json:"documents"`
	// Conflicts: files that are here with other content.
	Conflicts int `json:"conflicts"`
	// Files are the first MaxReviewFiles of them, by key. Not in the state.
	Files []Conflict `json:"files,omitempty"`
	// Default: what the import asked for of files that are here with other
	// content (ConflictsKeep or ConflictsTake), which choosing begins with.
	Default string `json:"default,omitempty"`
	// Local: what was made of a local repository; nil for an export.
	Local *LocalSummary `json:"local,omitempty"`
	// Fits: where all of it can go, as things were when it was read. Set where
	// the import asked for a summary (ImportOptions.Summary).
	Fits *Fits `json:"fits,omitempty"`
}

// Fits say whether all of an import can go into the base library, and into
// the cache: the base library takes as many entries as the limit of entries
// leaves beside it, the cache as many bytes as its limit.
type Fits struct {
	Base  bool `json:"base"`
	Cache bool `json:"cache"`
}

// A Conflict is a file that an import has with other content than the one here.
type Conflict struct {
	Key    string      `json:"key"`
	Kind   Kind        `json:"kind"`
	Here   FileVersion `json:"here"`
	Import FileVersion `json:"import"`
	// Text: both are small files of text, which can be compared line by line.
	Text bool `json:"text,omitempty"`
}

type FileVersion struct {
	SHA256  string    `json:"sha256"`
	Size    int64     `json:"size"`
	Fetched time.Time `json:"fetched"`
	Base    bool      `json:"base,omitempty"` // in the base library
}

const (
	ReviewFor      = 24 * time.Hour
	MaxReviewFiles = 1000
	MaxReviewText  = 256 << 10 // bytes of each of a conflict's files that are compared
)

// ReviewChoices end a review: they say, of each file that is here with other
// content, which stays.
type ReviewChoices struct {
	ID string `json:"id"`
	// Default is of the files that are not named: ConflictsKeep or ConflictsTake.
	Default string   `json:"default"`
	Take    []string `json:"take,omitempty"` // keys of which the import's is taken
	Keep    []string `json:"keep,omitempty"` // keys of which the one here stays
	// Base: into the base library or not, where that is other than the import
	// asked for; nil leaves it as it asked. A proxy without
	// FeatureLocalRepositories refuses it.
	Base *bool `json:"base,omitempty"`
}

// ReviewTexts are a conflict's two files, as text.
type ReviewTexts struct {
	Key    string `json:"key"`
	Here   string `json:"here"`
	Import string `json:"import"`
}

// ImportOptions say what becomes of an import. Without any, it goes into the
// cache, as an import always did.
type ImportOptions struct {
	// Base: into the base library, where nothing removes it to make room, and
	// where lists of versions get those of both.
	Base bool
	// Conflicts: what is taken of a file that is here and that the import has
	// with other content. ConflictsKeep when empty.
	Conflicts string
	// Summary: the import waits as with ConflictsReview, whatever Conflicts
	// says, so that an administrator sees what it has (Review.Local, of a
	// local repository) and where it fits (Review.Fits) before anything is
	// taken; Base and Conflicts are what choosing begins with. Meanwhile it is
	// held as the base library's, so that nothing goes to make room for it.
	// A proxy without FeatureImportSummary takes an export as the other
	// options say.
	Summary bool
}

// ImportOptions.Conflicts values.
const (
	ConflictsKeep   = "keep"   // what is here
	ConflictsTake   = "take"   // the import's
	ConflictsReview = "review" // nothing yet: the import waits until an administrator has chosen for each
)

// A Problem is something that a build did not get.
type Problem struct {
	At      time.Time `json:"at"`
	Kind    Kind      `json:"kind,omitempty"`
	Path    string    `json:"path"`   // that was asked for
	Client  string    `json:"client"` // the address of who asked
	Code    string    `json:"code"`
	Message string    `json:"message"`
	Host    string    `json:"host,omitempty"` // of the repository, or where it wanted to lead
	Status  int       `json:"status"`         // of the answer to the build
	Count   int       `json:"count"`          // times in a row
	// Present: what was missed is there now (an import or a fill has brought
	// it, or another build got it).
	Present bool `json:"present,omitempty"`
}

// Problem.Code values.
const (
	ProblemNotConfigured = "not-configured" // no repository of the kind, and not in the cache
	ProblemUnauthorized  = "unauthorized"
	ProblemFileHost      = "file-host"
	ProblemAddress       = "address"
	ProblemDNS           = "dns"
	ProblemTimeout       = "timeout"
	ProblemUnreachable   = "unreachable"
	ProblemTLS           = "tls"
	ProblemBadAnswer     = "bad-answer" // not what a repository answers
	ProblemMismatch      = "mismatch"   // not what the repository's own index says
	ProblemTooLarge      = "too-large"
	ProblemError         = "error" // the repository answered with an error
	ProblemBusy          = "busy"  // the repository asks to come back later
	ProblemDisk          = "disk"  // no room on the proxy's disk
	ProblemInternal      = "internal"
	ProblemStale         = "stale" // not a failure: the cached one was given out because the repository could not be asked
)

// An Error is a refusal of the proxy's management interface.
type Error struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Details map[string]string `json:"details,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Error.Code values.
const (
	CodeInvalidRequest    = "INVALID_REQUEST"
	CodeInvalidRepository = "INVALID_REPOSITORY" // Details["field"] says what of it
	// CodeAccountElsewhere: the saved account was entered for another address.
	CodeAccountElsewhere = "ACCOUNT_FOR_ANOTHER_ADDRESS"
	CodeInvalidArchive   = "INVALID_ARCHIVE"
	CodeCacheLimit       = "CACHE_LIMIT" // an import does not fit
	CodeBusy             = "BUSY"
	CodePermissionDenied = "PERMISSION_DENIED"
	CodeUnavailable      = "DEPENDENCIES_UNAVAILABLE" // the proxy does not answer
	// CodeNoReview: no import waits for a review, or not the one asked about.
	CodeNoReview = "NO_REVIEW"
	// CodeReviewWaiting: an import waits for a review, and no other is taken
	// until it has been committed or discarded.
	CodeReviewWaiting = "REVIEW_WAITING"
	// CodeNotText: the files of a conflict cannot be compared as text.
	CodeNotText = "NOT_TEXT"
	// CodeNoFill: there has been no fill since the proxy started.
	CodeNoFill = "NO_FILL"
	// CodeNothingToFill: none of the files of a request names anything to get.
	CodeNothingToFill = "NOTHING_TO_FILL"
)
