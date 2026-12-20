package webservice

import (
	"cmp"
	"context"
	"net/url"
	"slices"
)

var (
	_ CapabilityRunner = (*DockerRunner)(nil)
	_ CapabilityRunner = (*RunnerRPCClient)(nil)
	_ RunLogger        = (*DockerRunner)(nil)
	_ RunLogger        = (*RunnerRPCClient)(nil)
	_ TailLogger       = (*DockerRunner)(nil)
	_ TailLogger       = (*RunnerRPCClient)(nil)
)

// runnerFeatures are the parts of the Web 服务 contract this runner offers.
var runnerFeatures = []string{FeatureBuild, FeatureArtifactLaunch, FeatureSourceArtifact, FeatureWorkspacePreview, FeatureArtifactList, FeatureArtifactContent, FeatureDataBackup, FeatureLoopbackNetwork, FeatureSecretsFile, FeatureRestartLoop, FeatureUsage, FeatureLogRuns, FeatureLogTail}

// registry is the profile registry in force: the file's, or the flags'.
func (r *DockerRunner) registry() []profileEntry {
	if r.profiles != nil {
		return r.profiles
	}
	return flagProfiles(r.opts)
}

func (r *DockerRunner) findProfile(spec Spec) (profileEntry, error) {
	return lookupProfile(r.registry(), spec)
}

func (r *DockerRunner) image(ctx context.Context, reference string) (dockerImage, error) {
	var image dockerImage
	err := r.request(ctx, "GET", "/images/"+url.PathEscape(reference)+"/json", nil, &image)
	return image, err
}

// programs checks an entry's run image and returns what argv[0] may be (see
// profileEntry.commands). The reason says why the entry cannot run; the error
// is only that Docker could not be asked.
func (r *DockerRunner) programs(ctx context.Context, e profileEntry) (map[string]string, string, error) {
	if e.RunImage == "" {
		return nil, "no run image is configured", nil
	}
	if e.unlabelled { // Preflight checks that the image exists.
		programs, reason := e.commands(dockerImage{})
		return programs, reason, nil
	}
	image, err := r.image(ctx, e.RunImage)
	if statusIs(err, 404) {
		return nil, "run image " + e.RunImage + " is not present on this Docker host", nil
	}
	if err != nil {
		return nil, "", err
	}
	programs, reason := e.commands(image)
	return programs, reason, nil
}

// Profiles is an authenticated control-plane capability query. An optional
// runtime is never advertised merely because a model knows its profile name.
// A profile is listed when the version that a request without one selects can
// run; Capabilities has every version.
func (r *DockerRunner) Profiles(ctx context.Context) ([]string, error) {
	if err := r.Preflight(ctx); err != nil {
		return nil, err
	}
	profiles := []string{}
	seen := map[string]bool{}
	for _, e := range r.registry() {
		if seen[e.Profile] {
			continue
		}
		seen[e.Profile] = true
		if _, reason, err := r.programs(ctx, e); err == nil && reason == "" {
			profiles = append(profiles, e.Profile)
		}
	}
	return profiles, nil
}

// Capabilities reports the whole registry, usable or not, and what this runner
// can do beyond r79. An entry builds and runs independently: one without a run
// image may still serve another profile's build steps. The reason is why it
// does not run or, if it does, why it does not build although it is meant to.
func (r *DockerRunner) Capabilities(ctx context.Context) (Capabilities, error) {
	limits := r.opts.BuildLimits
	features := slices.Clone(runnerFeatures)
	if r.opts.DependencyProxy != "" {
		features = append(features, FeatureDependencies)
	}
	if r.opts.EgressGateway != "" {
		features = append(features, FeatureEgress)
	}
	result := Capabilities{Profiles: []ProfileInfo{}, Features: features, WebsitePool: r.pool.String(), BuildLimits: &limits, BuildConcurrency: r.opts.BuildConcurrency}
	// Volumes are prepared and measured with the helper image, whatever the
	// service itself runs in.
	missing := ""
	if _, err := r.image(ctx, r.opts.Image); statusIs(err, 404) {
		missing = "the runner's helper image " + r.opts.Image + " is not present on this Docker host"
	} else if err != nil {
		return Capabilities{}, err
	}
	dependencies, err := r.dependenciesMissing(ctx)
	if err != nil {
		return Capabilities{}, err
	}
	for _, e := range r.registry() {
		info := e.info()
		_, reason, err := r.programs(ctx, e)
		if err != nil {
			return Capabilities{}, err
		}
		if reason == "" {
			reason = missing
		}
		info.Run, info.Reason = reason == "", reason
		if missing == "" && e.BuildImage != "" {
			_, reason, err := r.buildImage(ctx, e)
			if err != nil {
				return Capabilities{}, err
			}
			reason = cmp.Or(reason, dependencies)
			info.Build = reason == ""
			if info.Run && !info.Build {
				info.Reason = "cannot build: " + reason
			}
		}
		result.Profiles = append(result.Profiles, info)
	}
	return result, nil
}
