package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/internal/testfs"
	"github.com/yosukeno/pogo/skillruntime"
	"github.com/yosukeno/pogo/skillruntime/core"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// Exercise the HTTP handlers directly: no listener or package process is
// needed to verify installation, discovery and rejection side effects.
func usabilityUploadServer(t *testing.T) (*Server, *skillruntime.Service, string) {
	t.Helper()
	base := testfs.SealedTempDir(t)
	service, err := skillruntime.NewManagementService(filepath.Join(base, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	service.Executor = &platformUploadExecutor{platform: "linux/amd64"}
	user := filepath.Join(base, "user", "skills")
	if err := os.MkdirAll(user, 0700); err != nil {
		t.Fatal(err)
	}
	m := &Manager{cfg: Config{SkillRuntime: service, SkillOptions: skills.Options{UserDir: user}}, studio: &studioStore{}}
	return &Server{mgr: m}, service, user
}

func usabilityUpload(s *Server, data []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/skills/upload", bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/zip")
	w := httptest.NewRecorder()
	s.handleSkillUpload(w, r)
	return w
}

func usabilityResolve(s *Server, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/skills/upload/resolve", strings.NewReader(fmt.Sprintf(`{"token":%q,"action":"replace"}`, token)))
	w := httptest.NewRecorder()
	s.handleSkillUploadResolve(w, r)
	return w
}

func unusableResponse(t *testing.T, w *httptest.ResponseRecorder) []skillruntime.SelectionIssue {
	t.Helper()
	var result struct {
		Error, Code, Status string
		Issues              []skillruntime.SelectionIssue
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != 400 || result.Code != "skill_unusable" || result.Status == "confirm_replace" || len(result.Issues) == 0 || result.Error != result.Issues[0].Message {
		t.Fatalf("unusable response: HTTP %d %s", w.Code, w.Body)
	}
	for _, issue := range result.Issues {
		if issue.Code == "" || !strings.ContainsFunc(issue.Message, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			t.Fatalf("missing Chinese reason: %+v", issue)
		}
	}
	return result.Issues
}

func uploadDirectorySnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		result[rel] = info.Mode().String()
		if info.Mode().IsRegular() {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			result[rel] += ":" + string(raw)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func assertNoSkillUploadDebris(t *testing.T, service *skillruntime.Service, user string) {
	t.Helper()
	for _, dir := range []string{filepath.Join(service.Root, ".skill-uploads"), filepath.Join(filepath.Dir(user), ".skill-uploads"), filepath.Join(service.Root, ".skill-checks")} {
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || len(entries) != 0 {
			t.Fatalf("upload debris in %s: %v %v", dir, entries, err)
		}
	}
}

func TestSkillUploadRejectsUnusableInstructionsWithoutChangingInstalledFiles(t *testing.T) {
	for _, reason := range []string{"description", "disabled", "browser", "collision", "collision-replace"} {
		t.Run(reason, func(t *testing.T) {
			s, service, user := usabilityUploadServer(t)
			body := "---\nname: demo\ndescription: Incoming description.\n---\nNew instructions.\n"
			write := func(path, content string) {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0640); err != nil {
					t.Fatal(err)
				}
			}
			switch reason {
			case "description":
				body = "---\nname: demo\n---\nNo description.\n"
			case "disabled":
				s.mgr.cfg.SkillOptions.Disabled = true
			case "browser":
				body = strings.Replace(body, "description:", "browser-task: true\ndescription:", 1)
			case "collision", "collision-replace":
				write(filepath.Join(user, "a.md"), body)
				if reason == "collision-replace" {
					write(filepath.Join(user, "demo", "SKILL.md"), "---\nname: old-name\ndescription: Original description.\n---\nOld instructions.\n")
					write(filepath.Join(user, "demo", "data", "original.bin"), "original bytes")
				}
			}
			initial, _ := skills.Load(s.mgr.SkillOptions())
			s.mgr.SetSkills(initial)
			beforeUser := uploadDirectorySnapshot(t, user)
			beforePackages := uploadDirectorySnapshot(t, filepath.Join(service.Root, "packages"))
			beforeCatalog, _ := os.ReadFile(filepath.Join(service.Root, "catalog.json"))
			archive := webZip(t, []webZipEntry{{name: "demo/SKILL.md", data: []byte(body), mode: 0644}})
			unusableResponse(t, usabilityUpload(s, archive))
			if !reflect.DeepEqual(beforeUser, uploadDirectorySnapshot(t, user)) || !reflect.DeepEqual(beforePackages, uploadDirectorySnapshot(t, filepath.Join(service.Root, "packages"))) {
				t.Fatal("rejected upload changed installed files")
			}
			afterCatalog, _ := os.ReadFile(filepath.Join(service.Root, "catalog.json"))
			if !bytes.Equal(beforeCatalog, afterCatalog) {
				t.Fatal("rejected upload changed catalog.json")
			}
			if !reflect.DeepEqual(initial, s.mgr.Skills()) {
				t.Fatal("rejected upload changed loaded skills")
			}
			assertNoSkillUploadDebris(t, service, user)
		})
	}
}

func TestSkillUploadAcceptsUsableInstructionsAndRuntime(t *testing.T) {
	for _, runtime := range []bool{false, true} {
		t.Run(fmt.Sprint(runtime), func(t *testing.T) {
			s, service, user := usabilityUploadServer(t)
			archive := webZip(t, []webZipEntry{{name: "demo/SKILL.md", data: []byte("---\nname: demo\ndescription: Good skill.\n---\nInstructions."), mode: 0644}})
			if runtime {
				archive = platformUploadZIP(t, "amd64", "1.0.0")
			}
			w := usabilityUpload(s, archive)
			var result struct {
				Ready    bool
				SkillIDs []string `json:"skill_ids"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if w.Code != 201 || !result.Ready || len(result.SkillIDs) != 1 {
				t.Fatalf("HTTP %d %s", w.Code, w.Body)
			}
			if !runtime {
				oldData := filepath.Join(user, "demo", "old.data")
				if err := os.WriteFile(oldData, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
				// Root-level SKILL.md exercises replacement when the extraction
				// root itself is renamed, rather than a wrapper within it.
				replacement := "---\nname: demo\ndescription: Updated skill.\n---\nReplacement."
				w = usabilityUpload(s, webZip(t, []webZipEntry{{name: "SKILL.md", data: []byte(replacement), mode: 0644}}))
				if w.Code != 201 {
					t.Fatalf("ordinary replacement: HTTP %d %s", w.Code, w.Body)
				}
				if got, err := os.ReadFile(filepath.Join(user, "demo", "SKILL.md")); err != nil || string(got) != replacement {
					t.Fatalf("replacement content: %s %v", got, err)
				}
				if _, err := os.Stat(oldData); !os.IsNotExist(err) {
					t.Fatal("replacement retained old files", err)
				}
				if list := s.mgr.Skills(); len(list) != 1 || list[0].Description != "Updated skill." {
					t.Fatalf("replacement metadata: %+v", list)
				}
			}
			assertNoSkillUploadDebris(t, service, user)
			if service.Executor.(*platformUploadExecutor).calls != 0 {
				t.Fatal("upload ran package code")
			}
		})
	}
}

func TestSkillUploadValidationCopyAndVersionConflictPreserveStore(t *testing.T) {
	for _, reason := range []string{"unreadable", "missing-root", "unsafe-path", "extension", "runtime-validation", "version-conflict"} {
		t.Run(reason, func(t *testing.T) {
			s, service, user := usabilityUploadServer(t)
			archive := []byte("unreadable ZIP")
			switch reason {
			case "missing-root":
				archive = webZip(t, []webZipEntry{{name: "README.md", data: []byte("No skill."), mode: 0644}})
			case "unsafe-path":
				archive = webZip(t, []webZipEntry{{name: "../escape", data: []byte("unsafe"), mode: 0644}})
			case "runtime-validation", "version-conflict":
				original := platformUploadZIP(t, "amd64", "1.0.0")
				if reason == "version-conflict" {
					if _, err := service.Import(bytes.NewReader(original)); err != nil {
						t.Fatal(err)
					}
				}
				zr, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
				if err != nil {
					t.Fatal(err)
				}
				var entries []webZipEntry
				for _, entry := range zr.File {
					r, err := entry.Open()
					if err != nil {
						t.Fatal(err)
					}
					data, err := io.ReadAll(r)
					r.Close()
					if err != nil {
						t.Fatal(err)
					}
					if reason == "runtime-validation" && entry.Name == core.ManifestFileName {
						var manifest map[string]any
						if err := json.Unmarshal(data, &manifest); err != nil {
							t.Fatal(err)
						}
						manifest["apiVersion"] = "pogo.skill/unknown"
						data, err = json.Marshal(manifest)
						if err != nil {
							t.Fatal(err)
						}
					}
					entries = append(entries, webZipEntry{name: entry.Name, data: data, mode: entry.Mode()})
				}
				if reason == "version-conflict" {
					entries = append(entries, webZipEntry{name: "references/extra.md", data: []byte("Changed archive."), mode: 0644})
				}
				archive = webZip(t, entries)
			}
			beforePackages := uploadDirectorySnapshot(t, filepath.Join(service.Root, "packages"))
			beforeUser := uploadDirectorySnapshot(t, user)
			beforeCatalog, _ := os.ReadFile(filepath.Join(service.Root, "catalog.json"))
			var w *httptest.ResponseRecorder
			if reason == "extension" {
				var form bytes.Buffer
				writer := multipart.NewWriter(&form)
				file, err := writer.CreateFormFile("file", "skill.txt")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.Write(archive); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest("POST", "/api/skills/upload", &form)
				r.Header.Set("Content-Type", writer.FormDataContentType())
				w = httptest.NewRecorder()
				s.handleSkillUpload(w, r)
			} else {
				w = usabilityUpload(s, archive)
			}
			if reason == "version-conflict" {
				if w.Code != 409 || !strings.Contains(w.Body.String(), "技能包没有通过校验") {
					t.Fatalf("version conflict changed: HTTP %d %s", w.Code, w.Body)
				}
			} else {
				unusableResponse(t, w)
			}
			afterCatalog, _ := os.ReadFile(filepath.Join(service.Root, "catalog.json"))
			if !bytes.Equal(beforeCatalog, afterCatalog) || !reflect.DeepEqual(beforePackages, uploadDirectorySnapshot(t, filepath.Join(service.Root, "packages"))) || !reflect.DeepEqual(beforeUser, uploadDirectorySnapshot(t, user)) {
				t.Fatal("validation rejection changed the store")
			}
			assertNoSkillUploadDebris(t, service, user)
		})
	}
}

func TestSkillUploadRejectsUnusableRuntimeBeforeConfirmAndResolve(t *testing.T) {
	for _, reason := range []string{"platform", "executor", "replace-platform", "resolve-platform", "resolve-executor", "revoked", "resolve-revoked"} {
		t.Run(reason, func(t *testing.T) {
			s, service, user := usabilityUploadServer(t)
			version := "1.0.0"
			if strings.Contains(reason, "replace") || strings.Contains(reason, "resolve") || reason == "revoked" {
				installed, err := service.Import(bytes.NewReader(platformUploadZIP(t, "amd64", version)))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(reason, "revoked") {
					if err := service.Revoke(installed.Ref.PackageDigest); err != nil {
						t.Fatal(err)
					}
					if reason == "resolve-revoked" {
						if _, err := service.Import(bytes.NewReader(platformUploadZIP(t, "amd64", "0.9.0"))); err != nil {
							t.Fatal(err)
						}
					}
				} else {
					version = "2.0.0"
				}
			}
			arch := "amd64"
			if strings.Contains(reason, "platform") {
				arch = "arm64"
			}
			if reason == "platform" {
				service.Executor = &platformUploadExecutor{platform: "linux/arm64"}
				arch = "amd64"
			}
			if strings.Contains(reason, "executor") {
				service.Executor = nil
				service.SetExecutionError(&skillruntime.ExecutionError{Code: "SANDBOX_UNAVAILABLE", Message: "本地技能沙箱缺少 bubblewrap，请使用包含运行器的 Pogo 镜像"})
			}
			beforeUser := uploadDirectorySnapshot(t, user)
			beforePackages := uploadDirectorySnapshot(t, filepath.Join(service.Root, "packages"))
			beforeCatalog, _ := os.ReadFile(filepath.Join(service.Root, "catalog.json"))
			archive := platformUploadZIP(t, arch, version)
			var w *httptest.ResponseRecorder
			if strings.HasPrefix(reason, "resolve") {
				stage := filepath.Join(service.Root, ".skill-uploads")
				if err := os.MkdirAll(stage, 0700); err != nil {
					t.Fatal(err)
				}
				token := strings.Repeat("a", 32)
				if err := os.WriteFile(filepath.Join(stage, "confirm-"+token+".zip"), archive, 0600); err != nil {
					t.Fatal(err)
				}
				w = usabilityResolve(s, token)
			} else {
				w = usabilityUpload(s, archive)
			}
			issues := unusableResponse(t, w)
			if strings.Contains(reason, "executor") && !strings.Contains(issues[0].Message, "服务器") {
				t.Fatalf("deployment cause unclear: %+v", issues)
			}
			if !reflect.DeepEqual(beforeUser, uploadDirectorySnapshot(t, user)) || !reflect.DeepEqual(beforePackages, uploadDirectorySnapshot(t, filepath.Join(service.Root, "packages"))) {
				t.Fatal("rejected runtime changed files")
			}
			afterCatalog, _ := os.ReadFile(filepath.Join(service.Root, "catalog.json"))
			if !bytes.Equal(beforeCatalog, afterCatalog) {
				t.Fatal("rejected runtime changed catalog")
			}
			assertNoSkillUploadDebris(t, service, user)
		})
	}
}

func TestManageSkillsOmitsUnusableWithoutChangingManagerCatalog(t *testing.T) {
	s, service, user := usabilityUploadServer(t)
	var corruptPath string
	for i, kind := range []string{"good", "revoked", "integrity", "platform"} {
		arch := "amd64"
		if kind == "platform" {
			arch = "arm64"
		}
		installed, err := service.Import(bytes.NewReader(platformUploadZIP(t, arch, fmt.Sprintf("%d.0.0", i+1))))
		if err != nil {
			t.Fatal(err)
		}
		if kind == "revoked" {
			if err := service.Revoke(installed.Ref.PackageDigest); err != nil {
				t.Fatal(err)
			}
		}
		if kind == "integrity" {
			p, err := service.Store.Load(installed.Ref)
			if err != nil {
				t.Fatal(err)
			}
			corruptPath = filepath.Join(p.Root, "package", "SKILL.md")
		}
	}
	if err := os.Chmod(corruptPath, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(corruptPath, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	loaded := bindingTestSkills(t)
	customPath := filepath.Join(user, "browser-task-user", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(customPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(customPath, []byte("---\nname: browser-task-user\ndescription: Browser task.\nbrowser-task: true\n---\nInstructions."), 0600); err != nil {
		t.Fatal(err)
	}
	custom, _ := skills.Load(s.mgr.SkillOptions())
	loaded = append(loaded, custom...)
	s.mgr.SetSkills(loaded)
	for _, endpoint := range []string{"manage", "studio"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/manage/skills", nil)
		if endpoint == "manage" {
			s.handleManageSkills(w, r)
		} else {
			s.handleCapabilities(w, r)
		}
		var result struct {
			Skills    []struct{ Name, Source string }
			Execution *skillruntime.ExecutionStatus
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 {
			t.Fatalf("HTTP %d %s", w.Code, w.Body)
		}
		bundleCount := 0
		webDevelopment, office := false, false
		for _, sk := range result.Skills {
			if sk.Name == "browser-use" || sk.Name == "browser-task-user" {
				t.Fatalf("deployment-only skill listed: %+v", sk)
			}
			if sk.Source == "bundle" {
				bundleCount++
			}
			webDevelopment = webDevelopment || sk.Name == "web-development"
			// Without the Office runtime its document readers still work.
			office = office || sk.Name == "office"
		}
		if bundleCount != 1 || !webDevelopment || !office {
			t.Fatalf("usable catalog incomplete: %s", w.Body)
		}
		if endpoint == "manage" && result.Execution == nil {
			t.Fatal("execution notice lost")
		}
	}
	if len(service.List()) != 4 || len(s.mgr.Skills()) != len(loaded) {
		t.Fatal("list filtering changed runtime/Agent catalog")
	}
	s.mgr.cfg.browser = &nativeBrowserConfig{}
	w := httptest.NewRecorder()
	s.mgr.officeForSession = func(string, string, *identity.Scope, *Hub) tools.OfficeLink { return nil }
	s.handleManageSkills(w, httptest.NewRequest("GET", "/api/manage/skills", nil))
	if !strings.Contains(w.Body.String(), `"name":"browser-use"`) || !strings.Contains(w.Body.String(), `"name":"office"`) {
		t.Fatalf("configured builtins hidden: %s", w.Body)
	}
	service.Executor = nil
	w = httptest.NewRecorder()
	s.handleManageSkills(w, httptest.NewRequest("GET", "/api/manage/skills", nil))
	var result struct {
		Skills    []struct{ Source string }
		Execution *skillruntime.ExecutionStatus
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	for _, sk := range result.Skills {
		if sk.Source == "bundle" {
			t.Fatal("unconfigured runtime listed")
		}
	}
	if result.Execution == nil || result.Execution.Configured {
		t.Fatal("execution notice missing while bundles hidden")
	}
}
