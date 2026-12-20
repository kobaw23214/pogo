package webservice

import (
	"context"
	"testing"
)

// withProfile changes what the platform says of a profile, as when an image of
// it was taken away.
func withProfile(t *testing.T, m *Manager, runner *buildingRunner, profile string, change func(*ProfileInfo)) {
	t.Helper()
	runner.set(func(r *capabilityRunner) {
		rows := append([]ProfileInfo(nil), r.caps.Profiles...)
		for i := range rows {
			if rows[i].Profile == profile {
				change(&rows[i])
			}
		}
		r.caps.Profiles = rows
	})
	if err := m.Preflight(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A result that is kept was built already. To start it again takes a profile
// that runs, and none that builds: a toolchain that is gone does not stand in
// the way back.
func TestAKeptResultNeedsNoBuildEnvironment(t *testing.T) {
	ctx := context.Background()
	noToolchain := func(row *ProfileInfo) { row.Build, row.Reason = false, "cannot build: its build image is missing" }
	type fixture struct {
		m             *Manager
		s             Scope
		runner        *buildingRunner
		gateway       *pickyGateway
		service       Record
		first, second BuildRun
	}
	make := func(t *testing.T) fixture {
		t.Helper()
		m, s, runner, gateway := buildingFixture(t)
		service, first := deployed(t, m, s, "svc")
		second := nextVersion(t, m, s, service.ServiceID, "v2")
		return fixture{m, s, runner, gateway, service, first, second}
	}
	built := func(f fixture) int {
		f.runner.bmu.Lock()
		defer f.runner.bmu.Unlock()
		return len(f.runner.created)
	}
	spec := goSpec("svc")

	for name, order := range map[string]func(fixture) ActivateOrder{
		"with the specification it ran with": func(f fixture) ActivateOrder {
			return ActivateOrder{OperationID: "back", ServiceID: f.service.ServiceID, Artifact: *f.first.Result}
		},
		"with one that says how it was built": func(f fixture) ActivateOrder {
			return ActivateOrder{OperationID: "back", ServiceID: f.service.ServiceID, Artifact: *f.first.Result, Spec: &spec}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := make(t)
			withProfile(t, f.m, f.runner, "go-web", noToolchain)
			before := built(f)
			run, err := f.m.ActivateResult(ctx, f.s, order(f))
			if err != nil {
				t.Fatal(err)
			}
			if done := waitRun(t, f.m, f.s, run.ID, runOver); done.State != RunSucceeded {
				t.Fatalf("%+v %+v", done, done.Error)
			}
			if r := waitGeneration(t, f.m, f.service.ServiceID, 3); r.Artifact == nil || r.Artifact.Digest != f.first.Result.Digest {
				t.Fatalf("%+v", r)
			}
			if built(f) != before {
				t.Fatal("it was built again")
			}
			// What has to be built is refused as ever, and nothing is stopped for it.
			writeProject(t, f.s, "svc", "v3")
			_, err = f.m.Deploy(ctx, f.s, DeployOrder{OperationID: "v3", ServiceID: f.service.ServiceID, Spec: goSpec("svc")})
			requireCode(t, err, "BUILD_UNAVAILABLE")
			_, err = f.m.Build(ctx, f.s, BuildOrder{OperationID: "build", Spec: goSpec("svc")})
			requireCode(t, err, "BUILD_UNAVAILABLE")
		})
	}
	t.Run("a platform that builds nothing any more", func(t *testing.T) {
		f := make(t)
		// The rows still say what they could build.
		f.runner.set(func(r *capabilityRunner) { r.caps.Features = without(r.caps.Features, FeatureBuild) })
		if err := f.m.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
		writeProject(t, f.s, "svc", "v3")
		_, err := f.m.Deploy(ctx, f.s, DeployOrder{OperationID: "v3", ServiceID: f.service.ServiceID, Spec: goSpec("svc")})
		requireCode(t, err, "BUILD_UNAVAILABLE")
		run, err := f.m.ActivateResult(ctx, f.s, ActivateOrder{OperationID: "back", ServiceID: f.service.ServiceID, Artifact: *f.first.Result, Spec: &spec})
		if err != nil {
			t.Fatal(err)
		}
		if done := waitRun(t, f.m, f.s, run.ID, runOver); done.State != RunSucceeded {
			t.Fatalf("%+v %+v", done, done.Error)
		}
	})
	t.Run("a new version that does not start", func(t *testing.T) {
		f := make(t)
		writeProject(t, f.s, "svc", "v3")
		bad := goSpec("svc")
		bad.StartArgv = append(bad.StartArgv, "--broken")
		f.gateway.sick("--broken", true)
		f.runner.with(func(r *buildingRunner) { r.hold = true })
		run, err := f.m.Deploy(ctx, f.s, DeployOrder{OperationID: "v3", ServiceID: f.service.ServiceID, Spec: bad})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, f.m, f.s, run.ID, func(run BuildRun) bool { return run.State == RunBuilding })
		// The toolchain goes while it is being built.
		withProfile(t, f.m, f.runner, "go-web", noToolchain)
		f.runner.with(func(r *buildingRunner) { r.hold = false })
		done := waitRun(t, f.m, f.s, run.ID, runOver)
		if done.State != RunFailed || done.Rollback == nil || done.Rollback.State != "restored" {
			t.Fatalf("%+v %+v", done, done.Rollback)
		}
		if r := waitGeneration(t, f.m, f.service.ServiceID, 4); r.Artifact.Digest != f.second.Result.Digest {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("a standing service that is restarted as it is", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		unit := unitScope(s, "wu_app")
		run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		done := waitRun(t, m, unit, run.ID, runOver)
		withProfile(t, m, runner, "go-web", noToolchain)
		bare := Scope{Owner: unit.Owner, Unit: unit.Unit}
		if _, err = m.Execute(ctx, bare, Request{Action: "restart", OperationID: "again", ServiceID: run.ServiceID}); err != nil {
			t.Fatal(err)
		}
		if r := waitGeneration(t, m, run.ServiceID, 2); r.Artifact == nil || r.Artifact.Digest != done.Result.Digest {
			t.Fatalf("%+v", r)
		}
		if update, err := m.SetServiceConfig(ctx, bare, run.ServiceID, ServiceConfig{MemoryMiB: 700}); err != nil || !update.Restarted || update.Error != nil {
			t.Fatalf("its settings: %+v %v", update, err)
		}
		waitGeneration(t, m, run.ServiceID, 3)
	})

	// One that does not run any more is refused before anything is stopped.
	for name, order := range map[string]func(fixture) error{
		"with the specification it ran with": func(f fixture) error {
			_, err := f.m.ActivateResult(ctx, f.s, ActivateOrder{OperationID: "back", ServiceID: f.service.ServiceID, Artifact: *f.first.Result})
			return err
		},
		"with one of its own": func(f fixture) error {
			_, err := f.m.ActivateResult(ctx, f.s, ActivateOrder{OperationID: "back", ServiceID: f.service.ServiceID, Artifact: *f.first.Result, Spec: &spec})
			return err
		},
	} {
		t.Run("a profile that does not run, "+name, func(t *testing.T) {
			f := make(t)
			withProfile(t, f.m, f.runner, "go-web", func(row *ProfileInfo) { row.Run, row.Build, row.Reason = false, false, "run image is missing" })
			requireCode(t, order(f), "PROFILE_UNAVAILABLE")
			if r, _ := f.m.current(f.service.ServiceID); r.State != "ready" || r.Generation != 2 {
				t.Fatalf("what runs: %+v", r)
			}
		})
	}
	t.Run("a profile that does not run, restarted as it is", func(t *testing.T) {
		m, s, runner, _ := buildingFixture(t)
		unit := unitScope(s, "wu_app")
		run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: goSpec("svc")})
		if err != nil {
			t.Fatal(err)
		}
		waitRun(t, m, unit, run.ID, runOver)
		withProfile(t, m, runner, "go-web", func(row *ProfileInfo) { row.Run, row.Build, row.Reason = false, false, "run image is missing" })
		_, err = m.Execute(ctx, Scope{Owner: unit.Owner, Unit: unit.Unit}, Request{Action: "restart", OperationID: "again", ServiceID: run.ServiceID})
		requireCode(t, err, "PROFILE_UNAVAILABLE")
		if r, _ := m.current(run.ServiceID); r.State != "ready" || r.Generation != 1 {
			t.Fatalf("what runs: %+v", r)
		}
	})
	// The specification is checked in every other way.
	t.Run("a specification that is wrong", func(t *testing.T) {
		f := make(t)
		for name, change := range map[string]func(*Spec){
			"steps":    func(s *Spec) { s.Build = append([]BuildStep(nil), BuildStep{Toolchain: "go"}) },
			"include":  func(s *Spec) { s.Artifact = &ArtifactSpec{Include: []string{"../out"}} },
			"nothing":  func(s *Spec) { s.Artifact = nil },
			"argv":     func(s *Spec) { s.StartArgv = nil },
			"variable": func(s *Spec) { s.Env = []EnvVar{{Name: "PORT", Value: "1"}} },
		} {
			wrong := goSpec("svc")
			change(&wrong)
			if _, err := f.m.ActivateResult(ctx, f.s, ActivateOrder{OperationID: "back-" + name, ServiceID: f.service.ServiceID, Artifact: *f.first.Result, Spec: &wrong}); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})
}

// A result of source that was not built is started again where the platform
// cannot keep another: that too is only about making one.
func TestAKeptResultOfSourceNeedsNoneMade(t *testing.T) {
	ctx := context.Background()
	m, _, unit, runner, _ := sourceFixture(t)
	spec := appSpec("app")
	spec.Artifact = &ArtifactSpec{Include: []string{"app.py", "static/**"}}
	first := deployApp(t, m, unit, "one", "", spec)
	if first.State != RunSucceeded || first.Result == nil {
		t.Fatalf("%+v", first)
	}
	made, err := m.Build(ctx, unit, BuildOrder{OperationID: "made", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, unit, made.ID, runOver); done.State != RunSucceeded || done.Result == nil || done.Result.Digest != first.Result.Digest {
		t.Fatalf("%+v %+v", done, done.Error)
	}
	second := deployApp(t, m, unit, "two", first.ServiceID, appSpec("app", "--two"))
	if second.State != RunSucceeded {
		t.Fatalf("%+v", second)
	}
	runner.set(func(r *capabilityRunner) { r.caps.Features = without(r.caps.Features, FeatureSourceArtifact) })
	withProfile(t, m, runner, "python-web", func(row *ProfileInfo) { row.Build = false })

	run, err := m.ActivateResult(ctx, unit, ActivateOrder{OperationID: "back", ServiceID: first.ServiceID, Artifact: *first.Result, Spec: &spec})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, m, unit, run.ID, runOver); done.State != RunSucceeded {
		t.Fatalf("%+v %+v", done, done.Error)
	}
	if r := waitGeneration(t, m, first.ServiceID, 3); r.Artifact == nil || r.Artifact.Digest != first.Result.Digest {
		t.Fatalf("%+v", r)
	}
	// One that would have to be made is refused as before.
	_, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "three", ServiceID: first.ServiceID, Spec: spec})
	requireCode(t, err, "BUILD_UNAVAILABLE")
	withProfile(t, m, runner, "python-web", func(row *ProfileInfo) { row.Build = true })
	_, err = m.Deploy(ctx, unit, DeployOrder{OperationID: "three", ServiceID: first.ServiceID, Spec: spec})
	requireCode(t, err, "INVALID_ARGUMENT")
}

// A website's result always comes of build steps, so what it is run with says
// them, as it did before.
func TestAWebsitesResultComesOfBuildSteps(t *testing.T) {
	m, s, _, _ := buildingFixture(t)
	service, first := deployed(t, m, s, "svc")
	nextVersion(t, m, s, service.ServiceID, "v2")
	spec := goSpec("svc")
	spec.Build, spec.Test = nil, nil
	_, err := m.ActivateResult(context.Background(), s, ActivateOrder{OperationID: "back", ServiceID: service.ServiceID, Artifact: *first.Result, Spec: &spec})
	requireCode(t, err, "INVALID_ARGUMENT")
}

// What has to run is the version the result was run with, and the runner has to
// start services from results at all.
func TestAKeptResultNeedsItsRuntime(t *testing.T) {
	ctx := context.Background()
	m, s, runner, _ := buildingFixture(t)
	unit := unitScope(s, "wu_app")
	bare := Scope{Owner: unit.Owner, Unit: unit.Unit}
	run, err := m.Deploy(ctx, unit, DeployOrder{OperationID: "one", Spec: goSpec("svc")})
	if err != nil {
		t.Fatal(err)
	}
	first := waitRun(t, m, unit, run.ID, runOver)
	if first.State != RunSucceeded {
		t.Fatalf("%+v", first)
	}
	same := func() {
		t.Helper()
		if r, _ := m.current(run.ServiceID); r.State != "ready" || r.Generation != 1 {
			t.Fatalf("what runs: %+v", r)
		}
	}
	orders := map[string]func(operation string) error{
		"restart": func(operation string) error {
			_, err := m.Execute(ctx, bare, Request{Action: "restart", OperationID: operation, ServiceID: run.ServiceID})
			return err
		},
		"recorded": func(operation string) error {
			_, err := m.ActivateResult(ctx, bare, ActivateOrder{OperationID: operation, ServiceID: run.ServiceID, Artifact: *first.Result})
			return err
		},
		"specified": func(operation string) error {
			spec := goSpec("svc")
			_, err := m.ActivateResult(ctx, bare, ActivateOrder{OperationID: operation, ServiceID: run.ServiceID, Artifact: *first.Result, Spec: &spec})
			return err
		},
	}

	// Its version is gone; another of the same language is not it.
	withProfile(t, m, runner, "go-web", func(row *ProfileInfo) { row.Version = "1.27" })
	for name, order := range orders {
		err := order("gone-" + name)
		requireCode(t, err, "PROFILE_UNAVAILABLE")
		if e := asError(err); e.Details["versions"] == nil {
			t.Errorf("%s: does not say which versions there are: %+v", name, e)
		}
		same()
	}
	update, err := m.SetServiceConfig(ctx, bare, run.ServiceID, ServiceConfig{MemoryMiB: 700})
	if err != nil || update.Restarted || update.Error == nil || update.Error.Code != "PROFILE_UNAVAILABLE" || !update.RestartRequired {
		t.Fatalf("its settings: %+v %v", update, err)
	}
	same()

	withProfile(t, m, runner, "go-web", func(row *ProfileInfo) { row.Version = "1.26" })
	runner.set(func(r *capabilityRunner) { r.caps.Features = without(r.caps.Features, FeatureArtifactLaunch) })
	if err = m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	for name, order := range orders {
		requireCode(t, order("launch-"+name), "BUILD_UNAVAILABLE")
		same()
	}
}

func without(all []string, one string) []string {
	kept := []string{}
	for _, s := range all {
		if s != one {
			kept = append(kept, s)
		}
	}
	return kept
}
