package schema

// Known cleanup actions. A cleanup item and a later signed order can
// hold only these names. An action is never shell text.
const (
	// ActionDeleteTree removes the folder at the path.
	ActionDeleteTree = "delete_tree"
	// ActionDeleteContents removes all entries in the folder at the
	// path, but not the folder.
	ActionDeleteContents = "delete_contents"
	// ActionDeleteGlob removes the entries in the folder at the path
	// whose names match the glob.
	ActionDeleteGlob = "delete_glob"
	// ActionDockerPruneImages removes the Docker images that are not
	// used for until_hours.
	ActionDockerPruneImages = "docker_prune_images"
	// ActionDockerBuilderPrune removes the Docker build cache that is
	// not used for until_hours.
	ActionDockerBuilderPrune = "docker_builder_prune"
	// ActionGoCacheTrim removes the files below the path that were not
	// used for unused_days.
	ActionGoCacheTrim = "go_cache_trim"
)

// Params of the known actions.
const (
	ParamUntilHours = "until_hours"
	ParamUnusedDays = "unused_days"
)

// ActionSpec tells what a known action does.
type ActionSpec struct {
	// Deletes is true when the action removes the path of the item. A
	// signed order then needs an allow root for the path.
	Deletes bool
	// NeedsPath is true when the item path is the target of the action.
	// For a tool action the path is for display and size only.
	NeedsPath bool
	// Params are the names of the typed params of the action.
	Params []string
	// Defaults are the values that the sampler gives the params.
	Defaults map[string]int64
}

// KnownActions holds each known action.
var KnownActions = map[string]ActionSpec{
	ActionDeleteTree:         {Deletes: true, NeedsPath: true},
	ActionDeleteContents:     {Deletes: true, NeedsPath: true},
	ActionDeleteGlob:         {Deletes: true, NeedsPath: true},
	ActionGoCacheTrim:        {Deletes: true, NeedsPath: true, Params: []string{ParamUnusedDays}, Defaults: map[string]int64{ParamUnusedDays: 7}},
	ActionDockerPruneImages:  {Params: []string{ParamUntilHours}, Defaults: map[string]int64{ParamUntilHours: 168}},
	ActionDockerBuilderPrune: {Params: []string{ParamUntilHours}, Defaults: map[string]int64{ParamUntilHours: 168}},
}

// Kinds of data that a recommendation removes.
const (
	KindBuildOutput = "build_output"
	KindCache       = "cache"
	KindPackages    = "packages"
	KindImages      = "images"
	KindModels      = "models"
	KindSDK         = "sdk"
	KindArchive     = "archive"
	KindInstaller   = "installer"
	KindLogs        = "logs"
)

// Values of ScanRec.Regen: does a tool make the data again.
const (
	// RegenYes: a tool makes the data again from local sources.
	RegenYes = "yes"
	// RegenDownload: a tool gets the data again from the network.
	RegenDownload = "download"
	// RegenNo: the data is gone after the cleanup.
	RegenNo = "no"
)

// Kinds of a Fingerprint.
const (
	FingerprintDir  = "dir"
	FingerprintFile = "file"
)

// Fingerprint is the lstat of an item at scan time. A later order
// compares it with the path before it removes the path.
type Fingerprint struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
	// Kind is FingerprintDir or FingerprintFile. It is empty for a tool
	// item, which removes no path.
	Kind string `json:"kind"`
	// Size is 0 for a folder. A file has its size.
	Size int64 `json:"size"`
	// Mtime is in Unix seconds.
	Mtime int64 `json:"mtime"`
}

// CleanupItem is one thing to remove.
type CleanupItem struct {
	// ID is "<rec id>/<n>", n from 1.
	ID     string `json:"id"`
	Action string `json:"action"`
	// Path is absolute. For a tool action it is for display and size
	// only.
	Path string `json:"path"`
	// Glob is set only for ActionDeleteGlob.
	Glob  string      `json:"glob,omitempty"`
	Bytes int64       `json:"bytes"`
	FP    Fingerprint `json:"fp"`
	// Params are the typed params of the action.
	Params map[string]int64 `json:"params,omitempty"`
}
