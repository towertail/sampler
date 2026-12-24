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

// CleanupOrderVersion is the v of a CleanupOrder.
const CleanupOrderVersion = 1

// CleanupOrder is the object that an approver signs. The WebAuthn
// challenge is cleanup.OrderHash of it. The sampler deletes only the
// items of a signed order.
type CleanupOrder struct {
	V         int    `json:"v"`
	ID        string `json:"id"`
	PlanID    string `json:"plan_id"`
	NodeID    string `json:"node_id"`
	MachineID string `json:"machine_id"`
	// IssuedTS and ExpiresTS are Unix seconds.
	IssuedTS  int64 `json:"issued_ts"`
	ExpiresTS int64 `json:"expires_ts"`
	// Nonce is base64url (no padding) of 16 random bytes.
	Nonce      string        `json:"nonce"`
	PlanDigest string        `json:"plan_digest"`
	Items      []CleanupItem `json:"items"`
}

// CleanupApproval is one WebAuthn assertion over an order. Each value is
// base64url with no padding.
type CleanupApproval struct {
	CredentialID      string `json:"credential_id"`
	AuthenticatorData string `json:"authenticator_data"`
	ClientDataJSON    string `json:"client_data_json"`
	Signature         string `json:"signature"`
}

// DiskCleanupPayload is the payload of a disk_cleanup message.
type DiskCleanupPayload struct {
	Order     CleanupOrder      `json:"order"`
	Approvals []CleanupApproval `json:"approvals"`
}

// Values of CleanupReport.State.
const (
	CleanupDone    = "done"
	CleanupRefused = "refused"
)

// Values of CleanupItemResult.State.
const (
	CleanupItemDeleted = "deleted"
	CleanupItemSkipped = "skipped"
	CleanupItemFailed  = "failed"
)

// Codes of a refused order (CleanupReport.Code).
const (
	CleanupOff      = "cleanup_off"
	RunsAsRoot      = "runs_as_root"
	BadPolicy       = "bad_policy"
	UnsupportedOS   = "unsupported_os"
	BadSignature    = "bad_signature"
	UnknownKey      = "unknown_key"
	TooFewApprovers = "too_few_approvers"
	WrongHost       = "wrong_host"
	Expired         = "expired"
	Replay          = "replay"
	NotAllowed      = "not_allowed"
	TooLarge        = "too_large"
	Busy            = "busy"
)

// Codes of a refused stop (StopReport.Code). A stop uses the codes of a
// cleanup order too.
const (
	StopOff     = "stop_off"
	RateLimited = "rate_limited"
	ProcessGone = "gone"
	Protected   = "protected"
)

// StopOrderVersion is the v of a StopOrder and a StopReport.
const StopOrderVersion = 1

// StopOrder stops one process. The WebAuthn challenge is
// cleanup.StopHash of it.
type StopOrder struct {
	V         int    `json:"v"`
	ID        string `json:"id"`
	NodeID    string `json:"node_id"`
	MachineID string `json:"machine_id"`
	PID       int32  `json:"pid"`
	// StartTS is UTC with 3 decimals and Z, as FormatTS gives. The host
	// refuses each other form.
	StartTS string `json:"start_ts"`
	Tree    bool   `json:"tree"`
	// IssuedTS and ExpiresTS are Unix seconds.
	IssuedTS  int64 `json:"issued_ts"`
	ExpiresTS int64 `json:"expires_ts"`
	// Nonce is base64url (no padding) of 16 random bytes.
	Nonce string `json:"nonce"`
}

// SignedStopPayload is the payload of a signed_stop message.
type SignedStopPayload struct {
	Order    StopOrder       `json:"order"`
	Approval CleanupApproval `json:"approval"`
}

// Values of StopReport.State. StopFailed means that the checks passed,
// but a signal gave an error.
const (
	StopDone    = "done"
	StopRefused = "refused"
	StopFailed  = "failed"
)

// StopReport is the body of PUT /v1/stop-orders/{id}/report.
type StopReport struct {
	V       int    `json:"v"`
	OrderID string `json:"order_id"`
	State   string `json:"state"`
	// Code is set for a refused stop.
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Approver is the fingerprint of the key that signed.
	Approver  string  `json:"approver,omitempty"`
	Termed    []int32 `json:"termed"`
	Killed    []int32 `json:"killed"`
	Gone      []int32 `json:"gone"`
	StartedTS string  `json:"started_ts"`
}

// CleanupReportVersion is the v of a CleanupReport and a
// CleanupPolicyReport.
const CleanupReportVersion = 1

// CleanupReport is the body of PUT /v1/cleanup-orders/{id}/report.
type CleanupReport struct {
	V       int    `json:"v"`
	OrderID string `json:"order_id"`
	// State is CleanupDone or CleanupRefused.
	State string `json:"state"`
	// Code is set for a refused order.
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Approvers are the fingerprints of the keys that signed.
	Approvers  []string            `json:"approvers"`
	Items      []CleanupItemResult `json:"items"`
	FreedBytes int64               `json:"freed_bytes"`
	StartedTS  string              `json:"started_ts"`
	DurationMs int64               `json:"duration_ms"`
}

// CleanupItemResult is the result of one item of an order.
type CleanupItemResult struct {
	ID string `json:"id"`
	// State is CleanupItemDeleted, CleanupItemSkipped or CleanupItemFailed.
	State      string `json:"state"`
	FreedBytes int64  `json:"freed_bytes"`
	Reason     string `json:"reason,omitempty"`
}

// CleanupPolicyReport is the body of PUT /v1/sampler/cleanup-policy. It
// tells the server what the host file allows. It holds no secret.
type CleanupPolicyReport struct {
	V       int  `json:"v"`
	Enabled bool `json:"enabled"`
	// StopEnabled is true when the host accepts signed stops.
	StopEnabled bool   `json:"stop_enabled"`
	OS          string `json:"os"`
	RunsAsRoot  bool   `json:"runs_as_root"`
	// Error is set when the host file is bad.
	Error            string                `json:"error,omitempty"`
	Allow            []string              `json:"allow"`
	Actions          []string              `json:"actions"`
	MaxBytesPerOrder int64                 `json:"max_bytes_per_order"`
	MinApprovers     int                   `json:"min_approvers"`
	Approvers        []CleanupApproverInfo `json:"approvers"`
}

// CleanupApproverInfo is one pinned key of the host file.
type CleanupApproverInfo struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// CleanupTrustStart is the body of POST /v1/sampler/cleanup-trust.
type CleanupTrustStart struct {
	Name      string `json:"name"`
	MachineID string `json:"machine_id"`
}

// CleanupTrustStartResponse is the reply of POST /v1/sampler/cleanup-trust.
type CleanupTrustStartResponse struct {
	PairingID string `json:"pairing_id"`
	// Code is the code that the person types in the app.
	Code      string `json:"code"`
	ExpiresTS string `json:"expires_ts"`
}

// Values of CleanupTrustPoll.State.
const (
	TrustWaiting = "waiting"
	TrustReady   = "ready"
	TrustExpired = "expired"
)

// CleanupTrustPoll is the reply of GET /v1/sampler/cleanup-trust/{id}.
// Key is set only when State is TrustReady.
type CleanupTrustPoll struct {
	State string           `json:"state"`
	Key   *CleanupTrustKey `json:"key,omitempty"`
}

// CleanupTrustKey is the approver key that a pairing gives.
type CleanupTrustKey struct {
	Name string `json:"name"`
	// User is the email of the owner of the key.
	User string `json:"user"`
	// CredentialID is base64url.
	CredentialID string `json:"credential_id"`
	// PublicKey is base64 (standard) of the SPKI DER.
	PublicKey string   `json:"public_key"`
	RPID      string   `json:"rp_id"`
	Origins   []string `json:"origins"`
	NodeID    string   `json:"node_id"`
}
