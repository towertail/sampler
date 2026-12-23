package scan

import (
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

var darwinRules = RuleSet{
	OS: "darwin",
	Rules: []Rule{
		{ID: "xcode-derived-data", Label: "Xcode DerivedData", Group: Safe, Kind: schema.KindBuildOutput, Regen: schema.RegenYes, Actions: actTree, Match: wholeDir("~/Library/Developer/Xcode/DerivedData")},
		{ID: "simulator-caches", Label: "iOS Simulator caches", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenYes, Actions: actTree, Match: wholeDir("~/Library/Developer/CoreSimulator/Caches")},
		{ID: "npm-cache", Label: "npm cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.npm/_cacache")},
		{ID: "yarn-cache", Label: "Yarn cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/Library/Caches/Yarn")},
		{ID: "pip-cache", Label: "pip cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/Library/Caches/pip")},
		{ID: "go-build-cache", Label: "Go build cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenYes, Actions: actGoCache, Match: wholeDir("~/Library/Caches/go-build")},
		{ID: "homebrew-cache", Label: "Homebrew downloads", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/Library/Caches/Homebrew")},
		{ID: "gradle-cache", Label: "Gradle caches", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.gradle/caches")},
		{ID: "bun-cache", Label: "Bun cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.bun/install/cache")},
		{ID: "uv-cache", Label: "uv cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.cache/uv")},
		{ID: "playwright-browsers", Label: "Playwright browsers", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/Library/Caches/ms-playwright")},
		{ID: "mise-cache", Label: "mise cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/Library/Caches/mise")},
		{ID: "golangci-lint-cache", Label: "golangci-lint cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenYes, Actions: actTree, Match: wholeDir("~/Library/Caches/golangci-lint")},
		// Not virtualenvs: the projects use them.
		{ID: "poetry-cache", Label: "Poetry cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: eachDir("~/Library/Caches/pypoetry/cache", "~/Library/Caches/pypoetry/artifacts")},
		{ID: "app-updates", Label: "App update downloads", Group: Safe, Kind: schema.KindInstaller, Regen: schema.RegenDownload, Actions: actTree, Match: suffixDirs("~/Library/Caches", ".ShipIt", "-updater")},
		{ID: "xcode-device-support", Label: "Xcode device support files", Group: Review, Kind: schema.KindSDK, Regen: schema.RegenYes, Actions: actTree, Match: wholeDir("~/Library/Developer/Xcode/iOS DeviceSupport")},
		{ID: "xcode-archives", Label: "Xcode archives", Group: Review, Kind: schema.KindArchive, Regen: schema.RegenNo, Actions: actTree, Match: wholeDir("~/Library/Developer/Xcode/Archives")},
		{ID: "ollama-models", Label: "Ollama models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.ollama/models")},
		{ID: "huggingface-hub", Label: "Hugging Face models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.cache/huggingface/hub")},
		{ID: "lm-studio-models", Label: "LM Studio models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: anyDir("~/.lmstudio/models", "~/.cache/lm-studio/models")},
		{ID: "node-modules", Label: "node_modules in old projects", Group: Review, Kind: schema.KindPackages, Regen: schema.RegenDownload, Actions: actTree, Match: staleNodeModules(30 * 24 * time.Hour)},
		{ID: "project-build", Label: "Build folders in idle projects", Group: Review, Kind: schema.KindBuildOutput, Regen: schema.RegenYes, Actions: actTree, Project: true, Match: projectDirs(projectAge, buildDirs...)},
		{ID: "project-output", Label: "Output folders in idle projects", Group: Review, Kind: schema.KindBuildOutput, Regen: schema.RegenDownload, Actions: actTree, Project: true, Match: projectDirs(projectAge, outputDirs...)},
		{ID: "old-releases", Label: "Old releases", Group: Review, Kind: schema.KindArchive, Regen: schema.RegenNo, Actions: actTree, Match: oldReleases(4)},
		{ID: "installers", Label: "Installers in Downloads", Group: Review, Kind: schema.KindInstaller, Regen: schema.RegenDownload, Actions: actGlob, Globs: []string{"*.dmg", "*.pkg"}, Match: dirGlobs("~/Downloads", "*.dmg", "*.pkg")},
		// The size of the Docker VM disk. Docker frees the space of
		// pruned images in it.
		{ID: "docker-images", Label: "Docker images", Group: Review, Kind: schema.KindImages, Regen: schema.RegenDownload, Actions: []string{schema.ActionDockerPruneImages}, Tool: schema.ActionDockerPruneImages, Match: toolHit("~/Library/Containers/com.docker.docker/Data/vms/0/data")},
		{ID: "orbstack-images", Label: "OrbStack images", Group: Review, Kind: schema.KindImages, Regen: schema.RegenDownload, Actions: []string{schema.ActionDockerPruneImages}, Tool: schema.ActionDockerPruneImages, Match: toolHit("~/Library/Group Containers/HUAQ24HBR6.dev.orbstack/data")},
	},
	Never: []string{
		"~/.Trash",
		"~/Library/Containers/com.docker.docker",
		"~/Library/Application Support/Postgres",
		"~/Library/Mobile Documents",
		"/opt/homebrew/var",
		"/usr/local/var",
		"/System",
	},
}
