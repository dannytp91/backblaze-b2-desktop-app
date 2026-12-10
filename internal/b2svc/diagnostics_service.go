package b2svc

import (
	"context"
	"runtime"
	"runtime/debug"
)

const (
	AppVersion       = "0.3.0"
	BlazerModulePath = "github.com/Backblaze/blazer"
	BackblazeConsole = "https://secure.backblaze.com/b2_buckets.htm"
)

// SDKCapabilityDTO describes how a B2 capability is handled by blazer/b2 and B2 Desktop.
type SDKCapabilityDTO struct {
	Feature string `json:"feature"`
	Status  string `json:"status"` // supported, workaround, console
	Notes   string `json:"notes"`
}

// DiagnosticsReportDTO summarizes runtime environment, blazer/b2 SDK metadata, and capability notes.
type DiagnosticsReportDTO struct {
	AppVersion          string             `json:"appVersion"`
	GoVersion           string             `json:"goVersion"`
	OS                  string             `json:"os"`
	Arch                string             `json:"arch"`
	SDKModule           string             `json:"sdkModule"`
	SDKVersion          string             `json:"sdkVersion"`
	KeyringBackend      string             `json:"keyringBackend"`
	ActiveAccountLabel  string             `json:"activeAccountLabel"`
	ActiveAccountScoped bool               `json:"activeAccountScoped"`
	WebConsoleURL       string             `json:"webConsoleUrl"`
	Capabilities        []SDKCapabilityDTO `json:"capabilities"`
}

// DiagnosticsService exposes read-only runtime and blazer/b2 SDK evaluation diagnostics to the UI.
type DiagnosticsService struct {
	session SessionProvider
}

func NewDiagnosticsService(session SessionProvider) *DiagnosticsService {
	return &DiagnosticsService{session: session}
}

func (d *DiagnosticsService) GetReport() DiagnosticsReportDTO {
	var acctLabel string
	var scoped bool
	if d.session != nil {
		if acct, _, err := d.session.ActiveSession(context.Background()); err == nil {
			acctLabel = acct.Label
			scoped = acct.IsRestricted
		}
	}

	return DiagnosticsReportDTO{
		AppVersion:          AppVersion,
		GoVersion:           runtime.Version(),
		OS:                  runtime.GOOS,
		Arch:                runtime.GOARCH,
		SDKModule:           BlazerModulePath,
		SDKVersion:          blazerSDKVersion(),
		KeyringBackend:      keyringBackendForOS(runtime.GOOS),
		ActiveAccountLabel:  acctLabel,
		ActiveAccountScoped: scoped,
		WebConsoleURL:       BackblazeConsole,
		Capabilities: []SDKCapabilityDTO{
			{
				Feature: "Upload Progress & Large-File Cancel",
				Status:  "supported",
				Notes:   "Uses b2.WithProgress + b2.WithCancelOnError (30s cancel ctx, 50 MB chunks) with explicit buffering/uploading/finalizing phases.",
			},
			{
				Feature: "Paged Prefix Listing",
				Status:  "workaround",
				Notes:   "b2.ObjectIterator has no exportable cursor token; b2client caches iterators under a 5-minute TTL keyed by opaque UUID cursors.",
			},
			{
				Feature: "Bucket-Restricted Application Keys",
				Status:  "supported",
				Notes:   "Manual bucket-name fallback via Client.Bucket(ctx, name) when listBuckets permission is absent.",
			},
			{
				Feature: "Full-Text & Tag Search (Tiers 1–3)",
				Status:  "workaround",
				Notes:   "B2 has no server-side FTS or tag index; handled locally via PostgreSQL tsvector/GIN, pure-Go DOCX/PDF/EXIF extractors, and opt-in pre-flight cost estimation.",
			},
			{
				Feature: "External Edit & Conflict Guard",
				Status:  "supported",
				Notes:   "Downloads to PID-tagged temp dir, watches SHA1 changes, and checks remote FileID before re-uploading.",
			},
			{
				Feature: "File Versions & Server-Side Rename",
				Status:  "supported",
				Notes:   "Lists hidden versions via b2.ListHidden; restores/renames via Bucket.Copy (< 5 GB) or Bucket.Compose (>= 5 GB, 4 GB parts, SSE-C blocked) + version-targeted delete.",
			},
			{
				Feature: "App Key CRUD, CORS & Lifecycle Rules",
				Status:  "supported",
				Notes:   "Managed in-app via Client.ListKeys/CreateKey/Key.Delete and Bucket.Update (LifecycleRules & CORSRules).",
			},
			{
				Feature: "Presigned Download URLs & Unfinished Uploads",
				Status:  "supported",
				Notes:   "Generates signed (1s–7d via Object.AuthURL) or public (Object.URL) links and lists/cancels unfinished large-file uploads via b2.ListUnfinished + Object.Cancel.",
			},
			{
				Feature: "In-App Media & File Preview",
				Status:  "supported",
				Notes:   "Streams images, PDFs, audio/video, and text via Wails v3 AssetOptions.Middleware (/_preview) directly from blazer readers without base64 JSON IPC.",
			},
		},
	}
}

func blazerSDKVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "v0.11.0"
	}
	for _, dep := range info.Deps {
		if dep.Path == BlazerModulePath && dep.Version != "" {
			return dep.Version
		}
	}
	return "v0.11.0"
}

func keyringBackendForOS(goos string) string {
	switch goos {
	case "darwin":
		return "macOS Keychain"
	case "windows":
		return "Windows Credential Manager"
	case "linux":
		return "Linux Secret Service (D-Bus)"
	default:
		return "OS Keyring"
	}
}
