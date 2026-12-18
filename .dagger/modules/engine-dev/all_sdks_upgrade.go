package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"dagger.io/dagger/core"
	"golang.org/x/mod/semver"

	"dagger/engine-dev/internal/dagger"
	"dagger/engine-dev/internal/dagger/clients/wolfi"
)

var allSdks = []string{"dang", "go", "typescript", "python", "java", "ruby", "php"}

const greetingsModule = `type Greetings {
  pub hello(name: String! = "world"): Container! {
    container.from("alpine:3.22").withExec(["echo", "Hello, " + name + "!"])
  }
}
`

// What the latest release generates stays up to date after an upgrade to this
// source's engine and CLI. The release's CLI and engine make a workspace with
// the dagger.io/sdk modules of seven SDKs at their newest versions, a Dang
// module greetings, and a module of each SDK with a client of greetings. This
// source's CLI and engine then run the SDKs' staleness checks on that
// workspace.
// +check
func (dev *EngineDev) AllSdksUpgrade(ctx context.Context) error {
	release, err := latestRelease(ctx)
	if err != nil {
		return err
	}
	image := core.NewContainer().From(engineImageRepo + ":" + release)
	engine := image.
		WithExposedPort(engineServicePort, dagger.ContainerWithExposedPortOpts{Protocol: dagger.NetworkProtocolTcp}).
		WithMountedCache(settings.EngineDefaultStateDir, core.NewCacheVolume("all-sdks-upgrade-"+rand.Text()), dagger.ContainerWithMountedCacheOpts{
			Sharing: dagger.CacheSharingModeLocked,
		}).
		AsService(dagger.ContainerAsServiceOpts{
			Args: []string{
				"--addr", fmt.Sprintf("tcp://0.0.0.0:%d", engineServicePort),
				"--network-name", "dagger-dev",
				"--network-cidr", dev.NetworkCidr(),
			},
			UseEntrypoint:            true,
			InsecureRootCapabilities: true,
		})
	client := wolfi.New().Container(wolfi.WolfiContainerOpts{Packages: []string{"git"}})
	ws := client.
		WithServiceBinding("dagger-engine", engine).
		WithEnvVariable("_EXPERIMENTAL_DAGGER_RUNNER_HOST", fmt.Sprintf("tcp://dagger-engine:%d", engineServicePort)).
		WithFile(settings.DaggerCLIPath, image.File(settings.DaggerCLIPath)).
		WithWorkdir("/ws").
		WithExec([]string{"git", "init"})
	run := func(dir string, args ...string) {
		ws = ws.WithWorkdir(dir).WithExec(withoutOuterSession(append([]string{"dagger"}, args...)...))
	}
	run("/ws", "init")
	for _, sdk := range allSdks {
		run("/ws", "install", "dagger.io/sdk/"+sdk)
	}
	run("/ws", "module", "init", "dang", "--path", "modules/greetings", "-y")
	ws = ws.WithNewFile("modules/greetings/main.dang", greetingsModule)
	for _, sdk := range allSdks {
		name := "my-" + sdk + "-mod"
		run("/ws", "module", "init", sdk, "--name", name, "-y")
		run("/ws/.dagger/modules/"+name, "module", "client", "add", "../../../modules/greetings", "--sdk="+sdk, "-y")
	}

	current, err := dev.InstallClient(ctx, client, nil)
	if err != nil {
		return err
	}
	_, err = current.
		WithDirectory("/ws", ws.Directory("/ws")).
		WithWorkdir("/ws").
		WithExec(withoutOuterSession("dagger", "--progress=report", "check", "dag://#WorkspaceSDK.generate.stale")).
		Sync(ctx)
	if err != nil {
		return fmt.Errorf("upgrade from %s: %w", release, err)
	}
	return nil
}

func latestRelease(ctx context.Context) (string, error) {
	tags, err := core.Git("https://github.com/dagger/dagger").Tags(ctx, core.GitRepositoryTagsOpts{Patterns: []string{"refs/tags/v*"}})
	if err != nil {
		return "", err
	}
	latest := ""
	for _, tag := range tags {
		if releaseVersion(tag) && semver.Compare(tag, latest) > 0 {
			latest = tag
		}
	}
	if latest == "" {
		return "", errors.New("github.com/dagger/dagger has no release tag")
	}
	return latest, nil
}
