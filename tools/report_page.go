package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// ReportPageName manages local HTML reports in an assistant's workspace.
const ReportPageName = "report_page"

// ReportPageDirectory is always relative to the host-selected conversation.
const ReportPageDirectory = "reports"

// MaxReportPageBytes bounds one page: a month's report is a few dozen
// kilobytes, and the template's styles about ten more.
const MaxReportPageBytes = 512 << 10

const (
	maxReportPageTitle = 120
	defaultReportLimit = 20
	maxReportLimit     = 50
)

// The host binds both operations to the same conversation directory. The
// caller cannot supply a directory, choose a filename or overwrite a report.
type ReportPageBackend interface {
	SavePage(ctx context.Context, title string, html []byte) (string, error)
	ListPages(ctx context.Context, limit int) (ReportPageList, error)
}

type ReportPageFile struct {
	Path       string    `json:"path"`
	Bytes      int64     `json:"bytes"`
	ModifiedAt time.Time `json:"modified_at"`
}

// No top-level path: listing a directory must not create a delivery card.
type ReportPageList struct {
	Directory string           `json:"directory"`
	Exists    bool             `json:"exists"`
	Files     []ReportPageFile `json:"files"`
	Truncated bool             `json:"truncated"`
}

// ReportPage is the assistant's one way to write: a new page, in one folder.
type ReportPage struct{ Backend ReportPageBackend }

func (*ReportPage) Name() string { return ReportPageName }
func (*ReportPage) Description() string {
	return "Manage local HTML reports in this conversation's reports/ folder. " +
		"Use action=list to find existing reports, newest first. An absent folder returns an empty list. " +
		"Use action=save (default) with title and html to create a new downloadable page. " +
		"Pass a complete standalone static HTML document with inline CSS, or a <main class=\"page\"> fragment for the work-report template. " +
		"No scripts, external resources, frames or forms. No other file or browser tool is required. " +
		"After saving, return the exact html-preview block from the result in your answer."
}
func (*ReportPage) ExecutionMode() ExecutionMode { return Sequential }
func (*ReportPage) IsReadOnly() bool             { return false }
func (*ReportPage) InputSchema() map[string]any {
	schema := object(nil, map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"save", "list"}, "description": "save a new report (default) or list local HTML files"},
		"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": maxReportLimit, "description": "list only, maximum files to return (default 20)"},
		"title":  prop("string", "required for save, the report title used to name the file"),
		"html":   prop("string", "required for save, a full static HTML document or <main class=\"page\">...</main> for the built-in template, up to 512 KiB"),
	})
	schema["additionalProperties"] = false
	return schema
}

func (t *ReportPage) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	var in struct {
		Action string `json:"action"`
		Limit  *int   `json:"limit"`
		Title  string `json:"title"`
		HTML   string `json:"html"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return Result{}, fmt.Errorf("report_page arguments: %w", err)
	}
	if len(bytes.TrimSpace(raw[dec.InputOffset():])) != 0 {
		return Result{}, errors.New("report_page expects one JSON object")
	}
	if t.Backend == nil {
		return Result{}, errors.New("report_page is not available in this conversation")
	}
	switch in.Action {
	case "list":
		if in.Title != "" || in.HTML != "" {
			return Result{}, errors.New("listing reports only accepts action and limit")
		}
		limit := defaultReportLimit
		if in.Limit != nil {
			limit = *in.Limit
		}
		if limit < 1 || limit > maxReportLimit {
			return Result{}, fmt.Errorf("report limit must be between 1 and %d", maxReportLimit)
		}
		listing, err := t.Backend.ListPages(ctx, limit)
		if err != nil {
			return Result{}, err
		}
		text, err := json.Marshal(listing)
		if err != nil {
			return Result{}, err
		}
		return Result{Text: string(text), Details: listing}, nil
	case "", "save":
		if in.Limit != nil {
			return Result{}, errors.New("limit is only valid when listing reports")
		}
	default:
		return Result{}, errors.New("report_page action must be save or list")
	}
	title := strings.Join(strings.Fields(in.Title), " ")
	if title == "" {
		return Result{}, errors.New("title is required")
	}
	if utf8.RuneCountInString(title) > maxReportPageTitle {
		return Result{}, fmt.Errorf("title exceeds %d characters", maxReportPageTitle)
	}
	if err := CheckReportPage(in.HTML); err != nil {
		return Result{}, err
	}
	rel, err := t.Backend.SavePage(ctx, title, []byte(in.HTML))
	if err != nil {
		return Result{}, err
	}
	details := map[string]string{"path": rel, "title": title}
	block, _ := json.Marshal(details)
	details["action"] = "save"
	details["directory"] = ReportPageDirectory
	details["name"] = path.Base(rel)
	details["media_type"] = "text/html"
	return Result{Text: "Saved " + rel + ". Show it in your answer with this block, exactly as written:\n```html-preview\n" + string(block) + "\n```", Details: details}, nil
}

// What a report page may not hold: anything that runs, loads or sends. The
// preview serves pages under a policy that stops all of it anyway; the page is
// also downloaded and opened on its own, where only what is in it holds.
var reportPageRefused = []struct {
	re   *regexp.Regexp
	what string
}{
	{regexp.MustCompile(`(?i)<\s*(?:script|iframe|frame|frameset|object|embed|applet|link|base|form)\b|<\s*meta\s[^>]*http-equiv`), "scripts, frames, linked files, forms or redirects"},
	{regexp.MustCompile(`(?i)\son[a-z]+\s*=`), "event handlers (on…=)"},
	{regexp.MustCompile(`(?i)javascript\s*:|vbscript\s*:`), "script addresses"},
	{regexp.MustCompile(`(?i)@import|url\(\s*['"]?\s*(?:https?:|//|file:)`), "styles loaded from elsewhere"},
	{regexp.MustCompile(`(?i)\s(?:src|srcset|href|action|poster|data)\s*=\s*['"]?\s*(?:https?:|//|file:)`), "remote addresses"},
}

// WholeReportPage reports whether html is a whole page rather than the part
// that goes into the template.
func WholeReportPage(html string) bool {
	head := strings.ToLower(strings.TrimSpace(html))
	return strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html")
}

// CheckReportPage says why a report, a whole page or the part that goes into
// the template, cannot be saved as a page, or nil.
func CheckReportPage(page string) error {
	if strings.TrimSpace(page) == "" {
		return errors.New("html is required")
	}
	if len(page) > MaxReportPageBytes {
		return fmt.Errorf("the page is %d bytes; a report page is at most %d", len(page), MaxReportPageBytes)
	}
	if !utf8.ValidString(page) {
		return errors.New("the page is not valid UTF-8")
	}
	if WholeReportPage(page) && !strings.Contains(strings.ToLower(page), "</html>") {
		return errors.New("the page ends before </html>")
	}
	for _, r := range reportPageRefused {
		if r.re.MatchString(page) {
			return fmt.Errorf("a report page holds only its own text and styles: remove the %s", r.what)
		}
	}
	return nil
}
