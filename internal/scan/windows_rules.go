package scan

import (
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

var windowsRules = RuleSet{
	OS: "windows",
	Rules: []Rule{
		{ID: "temp", Label: "Temporary files", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenNo, Actions: actContents, Match: dirContents("~/AppData/Local/Temp")},
		{ID: "crash-dumps", Label: "Crash dumps", Group: Safe, Kind: schema.KindLogs, Regen: schema.RegenNo, Actions: actTree, Match: wholeDir("~/AppData/Local/CrashDumps")},
		{ID: "npm-cache", Label: "npm cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/AppData/Local/npm-cache/_cacache")},
		{ID: "pip-cache", Label: "pip cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/AppData/Local/pip/cache")},
		{ID: "nuget-cache", Label: "NuGet HTTP cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/AppData/Local/NuGet/v3-cache")},
		{ID: "go-build-cache", Label: "Go build cache", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenYes, Actions: actGoCache, Match: wholeDir("~/AppData/Local/go-build")},
		{ID: "gradle-cache", Label: "Gradle caches", Group: Safe, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.gradle/caches")},
		{ID: "update-downloads", Label: "Windows Update downloads", Group: Safe, Elevated: true, Kind: schema.KindCache, Regen: schema.RegenDownload, Actions: actContents, Match: dirContents("C:/Windows/SoftwareDistribution/Download")},
		{ID: "ollama-models", Label: "Ollama models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.ollama/models")},
		{ID: "huggingface-hub", Label: "Hugging Face models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.cache/huggingface/hub")},
		{ID: "lm-studio-models", Label: "LM Studio models", Group: Review, Kind: schema.KindModels, Regen: schema.RegenDownload, Actions: actTree, Match: wholeDir("~/.lmstudio/models")},
		{ID: "node-modules", Label: "node_modules in old projects", Group: Review, Kind: schema.KindPackages, Regen: schema.RegenDownload, Actions: actTree, Match: staleNodeModules(90 * 24 * time.Hour)},
		{ID: "old-releases", Label: "Old releases", Group: Review, Kind: schema.KindArchive, Regen: schema.RegenNo, Actions: actTree, Match: oldReleases(4)},
		{ID: "installers", Label: "Installers in Downloads", Group: Review, Kind: schema.KindInstaller, Regen: schema.RegenDownload, Actions: actGlob, Globs: []string{"*.msi", "*.exe"}, Match: dirGlobs("~/Downloads", "*.msi", "*.exe")},
	},
	Never: []string{
		"C:/$Recycle.Bin",
		"~/AppData/Local/Docker",
		"C:/ProgramData/Docker",
		"C:/ProgramData/DockerDesktop",
		"C:/Program Files/PostgreSQL",
		"C:/ProgramData/MySQL",
		"C:/Windows/System32",
		"C:/Windows/WinSxS",
	},
}
