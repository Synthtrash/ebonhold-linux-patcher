package launcher

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"unicode"
)

const (
	DefaultGameSlug = "roguelike-prod"
	PTRGameSlug     = "roguelike"
)

func ValidGameSlug(slug string) bool {
	if slug == "" || len(slug) > 128 || strings.TrimSpace(slug) != slug {
		return false
	}
	if slug == "." || slug == ".." || strings.Contains(slug, "..") {
		return false
	}
	for _, r := range slug {
		if r == '/' || r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

type API interface {
	Login(context.Context, string, string) (string, error)
	Games(context.Context, string) (Manifest, error)
	Status(context.Context, string) (ServerStatus, error)
	Addons(context.Context, string) ([]Addon, error)
	DownloadURL(context.Context, string, string) (string, error)
	AddonDownloads(context.Context, string, []int64) ([]AddonDownload, error)
	Download(context.Context, string, io.Writer) error
}

// RealmStatusAPI is implemented by API clients that support per-realm status.
type RealmStatusAPI interface {
	RealmStatus(context.Context, string) (RealmStatus, error)
}

type Manifest struct {
	Success bool         `json:"success"`
	Data    ManifestData `json:"data"`
}

type ManifestData struct {
	Common struct {
		Files []ManifestFile `json:"files"`
	} `json:"common"`
	Games []Game `json:"games"`
}

type Game struct {
	Slug           string         `json:"slug"`
	Name           string         `json:"name,omitempty"`
	NameSideBar    string         `json:"name_side_bar,omitempty"`
	NameFull       string         `json:"name_full,omitempty"`
	Realmlist      string         `json:"realmlist"`
	RealmName      string         `json:"realm_name,omitempty"`
	RealmCategory  string         `json:"realm_category,omitempty"`
	OpensAt        string         `json:"opens_at,omitempty"`
	FileSourceSlug string         `json:"file_source_slug,omitempty"`
	Files          []ManifestFile `json:"files"`
}

func (g Game) DisplayName() string {
	for _, candidate := range [...]string{g.NameSideBar, g.NameFull, g.Name} {
		if clean := sanitizeGameLabel(candidate); clean != "" {
			return clean
		}
	}
	return ""
}

type ManifestFile struct {
	ID           string  `json:"id"`
	Path         string  `json:"file_path_from_game_root"`
	Hash         string  `json:"file_hash"`
	OptionSlug   *string `json:"option_slug"`
	UpdatePolicy string  `json:"update_policy,omitempty"`
}

func (f *ManifestFile) UnmarshalJSON(data []byte) error {
	type plain ManifestFile
	var decoded struct {
		*plain
		ID json.RawMessage `json:"id"`
	}
	decoded.plain = (*plain)(f)
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if len(decoded.ID) == 0 {
		return nil
	}
	if err := json.Unmarshal(decoded.ID, &f.ID); err == nil {
		return nil
	}
	var id json.Number
	if err := json.Unmarshal(decoded.ID, &id); err != nil {
		return err
	}
	f.ID = id.String()
	return nil
}

type ServerStatus struct {
	Online     bool   `json:"online"`
	ServerName string `json:"serverName"`
}

type RealmEndpointState struct {
	State string `json:"state"`
}

type RealmEntry struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type RealmStatus struct {
	CheckedAt string             `json:"checkedAt"`
	Auth      RealmEndpointState `json:"auth"`
	Realms    []RealmEntry       `json:"realms"`
}

// RealmByName returns the status entry matching a discovered realm name.
func (r RealmStatus) RealmByName(name string) (RealmEntry, bool) {
	want := strings.TrimSpace(name)
	if want == "" {
		return RealmEntry{}, false
	}
	for _, entry := range r.Realms {
		if strings.EqualFold(strings.TrimSpace(entry.Name), want) {
			return entry, true
		}
	}
	return RealmEntry{}, false
}

type Addon struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	FileSizeBytes any    `json:"file_size_bytes"`
	UpdatedAt     string `json:"updated_at"`
	Source        string `json:"source,omitempty"`
	Slug          string `json:"slug,omitempty"`
	Repo          string `json:"repo,omitempty"`
	Author        string `json:"author,omitempty"`
	Version       string   `json:"version,omitempty"`
	Custom        bool     `json:"custom,omitempty"`
	Folders       []string `json:"folders,omitempty"`
}

type AddonDownload struct {
	FileID   int64  `json:"file_id"`
	Filename string `json:"filename"`
	URL      string `json:"url"`
}

type LoginCredentials struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	Remember  bool   `json:"-"`
	AutoLogin bool   `json:"-"`
}

type LoginPrompt interface {
	PromptLogin(ctx context.Context, allowRemember bool) (LoginCredentials, error)
}

type Progress struct {
	Stage        string
	Message      string
	Path         string
	Current      int
	Issue        string // Verification result: "missing", "mismatch", or "unreadable".
	Total        int
	BytesCurrent int64
	BytesTotal   int64
	Fraction     float64
}

type ProgressFunc func(Progress)
type CredentialStore struct {
	Root string
}

type Authenticator struct {
	API   API
	Store *CredentialStore
	// A nil prompt makes background checks use only the cached token.
	Prompt   LoginPrompt
	ReadOnly bool
	Warning  string
	OnSignIn func(remembered, autoLogin bool)
}

type UpdateOptions struct {
	GameSlug     string
	Quick        bool
	Full         bool
	Verify       bool
	DryRun       bool
	Language     string
	ManageHD     bool
	HDCharacters bool
	HDCreatures  bool
	OptionSlugs  []string
}

type GameOption struct {
	Slug   string
	Kind   string
	Locale string
	Paths  []string
}

type FileFailure struct {
	Path   string
	Reason string
}

type UpdateResult struct {
	Token            string
	Checked          int
	Current          int
	Downloaded       int
	Missing          int
	Mismatched       int
	FailedFiles      []FileFailure
	FilesUpdated     bool
	RealmlistUpdated bool
	PlannedPaths     []string
	RemovedPaths     []string
}
