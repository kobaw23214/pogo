package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/yosukeno/pogo/skillruntime"
	"github.com/yosukeno/pogo/skillruntime/core"
)

type platformUploadExecutor struct {
	webStubExecutor
	platform string
	calls    int
}

func (e *platformUploadExecutor) ExecutionPlatform() string { return e.platform }
func (e *platformUploadExecutor) Execute(context.Context, skillruntime.Execution) ([]byte, error) {
	e.calls++
	return nil, errors.New("upload must not execute a package")
}
func (e *platformUploadExecutor) ExecuteDetailed(context.Context, skillruntime.Execution) (skillruntime.DetailedResult, error) {
	e.calls++
	return skillruntime.DetailedResult{}, errors.New("upload must not execute a package")
}

func platformUploadZIP(t *testing.T, arch, version string) []byte {
	t.Helper()
	data := webRuntimePackageZip(t, "org.test.platform", version)
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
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
		if entry.Name == core.ManifestFileName {
			var manifest map[string]any
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			manifest["runtimes"].([]any)[0].(map[string]any)["platform"].(map[string]any)["arch"] = arch
			data, err = json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
		}
		entries = append(entries, webZipEntry{name: entry.Name, data: data, mode: entry.Mode()})
	}
	return webZip(t, entries)
}

func TestSkillUploadChecksPlatformBeforeInstallationWithoutExecuting(t *testing.T) {
	t.Setenv("POGO_PLATFORM", "")
	for _, tc := range []struct {
		name, hostArch, packageArch string
		ready                       bool
	}{
		{"amd64", "amd64", "amd64", true},
		{"arm64", "arm64", "arm64", true},
		{"amd64-package-on-arm64", "arm64", "amd64", false},
		{"arm64-package-on-amd64", "amd64", "arm64", false},
		{"executor-unavailable", "", "amd64", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, service, user := usabilityUploadServer(t)
			executor := &platformUploadExecutor{platform: "linux/" + tc.hostArch}
			if tc.hostArch != "" {
				service.Executor = executor
			} else {
				service.Executor = nil
				service.ExecutionIssue = "部署平台与当前运行架构不一致"
				service.ExecutionIssueCode = "PLATFORM_MISMATCH"
			}
			w := usabilityUpload(s, platformUploadZIP(t, tc.packageArch, "1.0.0"))
			if !tc.ready {
				issues := unusableResponse(t, w)
				if len(service.List()) != 0 {
					t.Fatal("unusable package installed")
				}
				if tc.hostArch != "" {
					raw, _ := json.Marshal(issues)
					if !bytes.Contains(raw, []byte("linux/amd64")) || !bytes.Contains(raw, []byte("linux/arm64")) {
						t.Fatalf("platform mismatch lacks both platforms: %s", raw)
					}
				}
				assertNoSkillUploadDebris(t, service, user)
				return
			}
			var result struct {
				Status   string
				Ready    bool
				SkillIDs []string `json:"skill_ids"`
				Issues   []skillruntime.SelectionIssue
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if w.Code != 201 || result.Status != "installed" || !result.Ready || len(result.SkillIDs) != 1 || len(result.Issues) != 0 {
				t.Fatalf("HTTP %d %s", w.Code, w.Body)
			}
			plan, err := service.PlanSelection(skillruntime.Selection{SkillIDs: result.SkillIDs})
			if err != nil || !plan.Ready {
				t.Fatalf("upload and selection disagree: %+v %v", plan, err)
			}
			w = usabilityUpload(s, platformUploadZIP(t, tc.packageArch, "2.0.0"))
			var confirmation struct {
				Status string
				Token  string `json:"confirm_token"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &confirmation); err != nil {
				t.Fatal(err)
			}
			if w.Code != 200 || confirmation.Status != "confirm_replace" || confirmation.Token == "" {
				t.Fatalf("HTTP %d %s", w.Code, w.Body)
			}
			w = usabilityResolve(s, confirmation.Token)
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if w.Code != 201 || !result.Ready || len(service.List()) != 1 || service.List()[0].Ref.Version != "2.0.0" {
				t.Fatalf("HTTP %d %s", w.Code, w.Body)
			}
			if executor.calls != 0 {
				t.Fatalf("upload ran package code %d times", executor.calls)
			}
			assertNoSkillUploadDebris(t, service, user)
		})
	}
}
