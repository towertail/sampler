package scan

import (
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

var linuxRules = RuleSet{
	OS: "linux",
	Rules: []Rule{
		{ID: "apt-archives", Label: "APT package cache", Group: Safe, Elevated: true, Kind: schema.KindPackages, Regen: schema.RegenDownload, Actions: actGlob, Globs: []string{"*.deb"}, Match: dirGlobs("/var/cache/apt/archives", "*.deb")},
		{ID: "journal-archives", Label: "Archived systemd journals", Group: Safe, Elevated: true, Kind: schema.KindLogs, Regen: schema.RegenNo, Actions: actGlob, Globs: []string{"*@*.journal"}, Match: subtreeGlob("/var/log/journal", "*@*.journal")},
		{ID: "rotated-logs", Label: "Rotated logs", Group: Safe, Elevated: true, Kind: schema.KindLogs, Regen: schema.RegenNo, Actions: actGlob, Globs: []string{"*.gz"}, Match: subtreeGlob("/var/log", "*.gz")},
		{ID: "crash-reports", Label: "Crash reports", Group: Safe, Elevated: true, Kind: schema.KindLogs, Regen: schema.RegenNo, Actions: actContents, Match: dirContents("/var/crash")},
		{ID: "npm-cache", Label: "npm cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.npm/_cacache")},
		{ID: "yarn-cache", Label: "Yarn cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.cache/yarn")},
		{ID: "pip-cache", Label: "pip cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.cache/pip")},
		{ID: "go-build-cache", Label: "Go build cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenYes, Actions: actGoCache, Match: wholeDir("~/.cache/go-build")},
		{ID: "gradle-cache", Label: "Gradle caches", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.gradle/caches")},
		{ID: "thumbnails", Label: "Thumbnail cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenYes, Actions: actTree, Match: wholeDir("~/.cache/thumbnails")},
		{ID: "ollama-models", Label: "Ollama models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.ollama/models")},
		{ID: "ollama-service-models", Label: "Ollama models (service)", Group: Review, Elevated: true, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("/usr/share/ollama/.ollama/models")},
		{ID: "huggingface-hub", Label: "Hugging Face models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.cache/huggingface/hub")},
		{ID: "node-modules", Label: "node_modules in old projects", Group: Review, Kind: schema.KindPackages, Regen: schema.RegenDownload, Actions: actTree, Match: staleNodeModules(90 * 24 * time.Hour)},
		{ID: "old-releases", Label: "Old releases", Group: Review, Kind: schema.KindArchive, Regen: schema.RegenNo, Actions: actTree, Match: oldReleases(4)},
		{ID: "installers", Label: "Packages in Downloads", Group: Review, Kind: schema.KindInstaller, Regen: schema.RegenDownload, Actions: actGlob, Globs: []string{"*.deb", "*.rpm", "*.AppImage"}, Match: dirGlobs("~/Downloads", "*.deb", "*.rpm", "*.AppImage")},
		// Only root can read the Docker data, so these recs are elevated
		// and have no items.
		{ID: "docker-images", Label: "Docker images", Group: Review, Elevated: true, Kind: schema.KindImages, Regen: schema.RegenDownload, Actions: []string{schema.ActionDockerPruneImages}, Tool: schema.ActionDockerPruneImages, Match: toolHit("/var/lib/docker/overlay2")},
		{ID: "docker-build-cache", Label: "Docker build cache", Group: Safe, Elevated: true, Kind: schema.KindCache, Regen: schema.RegenYes, Actions: []string{schema.ActionDockerBuilderPrune}, Tool: schema.ActionDockerBuilderPrune, Match: toolHit("/var/lib/docker/buildkit")},
	},
	Never: []string{
		"~/.local/share/Trash",
		"/var/lib/docker",
		"/var/lib/containerd",
		"/var/lib/postgresql",
		"/var/lib/mysql",
		"/var/lib/mongodb",
		"/var/lib/redis",
		"/boot",
		"/proc",
		"/sys",
	},
}
