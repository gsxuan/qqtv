package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type AIConfig struct {
	BaseURL    string `json:"baseUrl"`
	APIKey     string `json:"apiKey"`
	Model      string `json:"model"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
	LastTest   string `json:"lastTest,omitempty"`
	LastTestOK bool   `json:"lastTestOk,omitempty"`
	LastTestAt string `json:"lastTestAt,omitempty"`
}

const (
	UserRoleAdmin = "admin"
	UserRoleUser  = "user"
)

type UserAccount struct {
	Username     string `json:"username"`
	Salt         string `json:"salt,omitempty"`
	PasswordHash string `json:"passwordHash,omitempty"`
	Role         string `json:"role"`
	Disabled     bool   `json:"disabled,omitempty"`
	TokenVersion string `json:"tokenVersion,omitempty"`
	CreatedAt    string `json:"createdAt,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
	// 家长控制：最大可看评分（0 表示不限制）。评分高于该值的影片对该用户隐藏。
	MaxRating    float64 `json:"maxRating,omitempty"`
	// 家长控制：是否启用内容分级限制。
	ParentalLock bool    `json:"parentalLock,omitempty"`
	// 家长控制：最大允许的内容分级（如 "PG-13"、"TV-14"，空表示不按分级限制）。
	MaxContentRating string `json:"maxContentRating,omitempty"`
}

type SecurityConfig struct {
	Enabled              bool                    `json:"enabled"`
	Username             string                  `json:"username,omitempty"`
	PasswordHash         string                  `json:"passwordHash,omitempty"`
	Salt                 string                  `json:"salt,omitempty"`
	SessionSecret        string                  `json:"sessionSecret,omitempty"`
	APIToken             string                  `json:"apiToken,omitempty"`
	RevokedTokens        map[string]int64        `json:"revokedTokens,omitempty"`
	AllowPrivateUpstream bool                    `json:"allowPrivateUpstream,omitempty"`
	TrustProxy           bool                    `json:"trustProxy,omitempty"`
	AllowedOrigins       []string                `json:"allowedOrigins,omitempty"`
	MaxStreams           int                     `json:"maxStreams,omitempty"`
	LoginMaxFails        int                     `json:"loginMaxFails,omitempty"`
	LoginBanDays         int                     `json:"loginBanDays,omitempty"`
	LoginBans            map[string]int64        `json:"loginBans,omitempty"`
	// 是否允许用户自助注册普通账号（默认关闭，仅管理员可建号）。
	AllowSignup          bool                    `json:"allowSignup,omitempty"`
	UpdatedAt            string                  `json:"updatedAt,omitempty"`
	Users                map[string]*UserAccount `json:"users,omitempty"`
}

type PlaybackConfig struct {
	AdBlock          *bool    `json:"adBlock,omitempty"`
	AdBlockStrict    bool     `json:"adBlockStrict,omitempty"`
	AdBlockGroups    int      `json:"adBlockGroups,omitempty"`
	AdBlockMinKeep   float64  `json:"adBlockMinKeep,omitempty"`
	AdBlockRules     []string `json:"adBlockRules,omitempty"`
	AdBlockWhitelist []string `json:"adBlockWhitelist,omitempty"`
	SegmentCacheMB   int      `json:"segmentCacheMB,omitempty"`
	SegmentCacheOff  bool     `json:"segmentCacheOff,omitempty"`
	AutoSkipIntro    *bool    `json:"autoSkipIntro,omitempty"`
	DanmakuAPI       string   `json:"danmakuApi,omitempty"`
	UpdatedAt        string   `json:"updatedAt,omitempty"`
}

type MetaConfig struct {
	TMDBKey    string `json:"tmdbKey,omitempty"`
	Language   string `json:"language,omitempty"`
	AutoEnrich *bool  `json:"autoEnrich,omitempty"`
	UpdatedAt  string `json:"updatedAt,omitempty"`
}

type NotifyConfig struct {
	Enabled    bool   `json:"enabled"`
	WebhookURL string `json:"webhookUrl,omitempty"`
	Format     string `json:"format,omitempty"` // generic | ntfy | telegram | wecom | json
	UpdatedAt  string `json:"updatedAt,omitempty"`
}

type Title struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	OriginalTitle string    `json:"originalTitle,omitempty"`
	Year          int       `json:"year,omitempty"`
	Description   string    `json:"description,omitempty"`
	License       string    `json:"license,omitempty"`
	Tags          []string  `json:"tags,omitempty"`
	DurationSec   int       `json:"durationSec,omitempty"`
	Poster        string    `json:"poster,omitempty"`
	Rating        float64   `json:"rating,omitempty"`
	Genres        []string  `json:"genres,omitempty"`
	Regions       []string  `json:"regions,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
	TypeName      string    `json:"typeName,omitempty"`
	SkillID       string    `json:"skillId"`
	SkillName     string    `json:"skillName,omitempty"`
	Dynamic       bool      `json:"dynamic,omitempty"`
}

// Episode is one playable episode of a source. URL is empty for JS-extended
// sources whose playback URL must be resolved lazily from Ext via getPlayinfo.
type Episode struct {
	Name string          `json:"name"`
	URL  string          `json:"url,omitempty"`
	Ext  json.RawMessage `json:"ext,omitempty"`
}

type ClientProbe struct {
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	TTFBMs  int       `json:"ttfbMs"`
	TotalMs int       `json:"totalMs"`
	Kbps    int       `json:"kbps"`
	Error   string    `json:"error,omitempty"`
}

type SourceStats struct {
	Attempts        int          `json:"attempts"`
	OK              int          `json:"ok"`
	SumKbps         int64        `json:"sumKbps"`
	SumTTFBMs       int64        `json:"sumTtfbMs"`
	Sessions        int          `json:"sessions"`
	Stalls          int          `json:"stalls"`
	LastClientProbe *ClientProbe `json:"lastClientProbe,omitempty"`
}

type Source struct {
	ID          string            `json:"id"`
	TitleID     string            `json:"titleId"`
	SkillID     string            `json:"skillId"`
	Label       string            `json:"label"`
	Kind        string            `json:"kind"` // local | hls | mp4
	URL         string            `json:"url"`
	Quality     string            `json:"quality,omitempty"`
	BitrateKbps int               `json:"bitrateKbps,omitempty"`
	Notes       string            `json:"notes,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Enabled     bool              `json:"enabled"`
	InSkill     bool              `json:"inSkill"`
	SiteKey     string            `json:"siteKey,omitempty"`
	PageURL     string            `json:"pageUrl,omitempty"`
	Episodes    []Episode         `json:"episodes,omitempty"`
	LastProbe   *ClientProbe      `json:"lastProbe,omitempty"`
	Stats       SourceStats       `json:"stats"`
}

type Progress struct {
	DeviceID     string    `json:"deviceId"`
	TitleID      string    `json:"titleId"`
	SourceID     string    `json:"sourceId"`
	PositionSec  float64   `json:"positionSec"`
	DurationSec  float64   `json:"durationSec"`
	EpisodeIndex int       `json:"episodeIndex,omitempty"`
	EpisodeName  string    `json:"episodeName,omitempty"`
	EpisodeCount int       `json:"episodeCount,omitempty"`
	Completed    bool      `json:"completed"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type Settings struct {
	AI       AIConfig       `json:"ai"`
	Tasks    TaskConfig     `json:"tasks"`
	Security SecurityConfig `json:"security"`
	Playback PlaybackConfig `json:"playback"`
	Meta     MetaConfig     `json:"meta"`
	Notify   NotifyConfig   `json:"notify"`
	Vip      VipConfig      `json:"vip"`
	// Features holds explicit overrides for module switches; missing keys fall back to defaults (enabled).
	Features      map[string]bool `json:"features,omitempty"`
	HotCategories []string        `json:"hotCategories,omitempty"`
}

// VipConfig stores user overrides for the VipVideo-derived site directory and VIP parse lines.
// Empty Platforms/Lines fall back to the embedded VipVideo defaults.
type VipConfig struct {
	Platforms []VipPlatform `json:"platforms,omitempty"`
	Lines     []VipLine     `json:"lines,omitempty"`
	UpdatedAt string        `json:"updatedAt,omitempty"`
}

// TaskItem is one scheduled maintenance task configured from the settings page.
type TaskItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	IntervalMin int    `json:"intervalMin"`
	LastRunAt   string `json:"lastRunAt,omitempty"`
	LastOK      bool   `json:"lastOk,omitempty"`
	LastMessage string `json:"lastMessage,omitempty"`
	Runs        int    `json:"runs,omitempty"`
}

type TaskConfig struct {
	Enabled          bool       `json:"enabled"`
	CleanDynamicDays int        `json:"cleanDynamicDays"`
	CleanHistoryDays int        `json:"cleanHistoryDays"`
	Items            []TaskItem `json:"items"`
	UpdatedAt        string     `json:"updatedAt,omitempty"`
}

type AIUsageByModel struct {
	Calls            int   `json:"calls"`
	PromptTokens     int64 `json:"promptTokens"`
	CompletionTokens int64 `json:"completionTokens"`
	TotalTokens      int64 `json:"totalTokens"`
}

type AICallLog struct {
	At               time.Time `json:"at"`
	Kind             string    `json:"kind"`
	Model            string    `json:"model"`
	SessionID        string    `json:"sessionId,omitempty"`
	PromptTokens     int       `json:"promptTokens"`
	CompletionTokens int       `json:"completionTokens"`
	TotalTokens      int       `json:"totalTokens"`
	CachedTokens     int       `json:"cachedTokens,omitempty"`
	Ms               int       `json:"ms"`
	OK               bool      `json:"ok"`
	Error            string    `json:"error,omitempty"`
}

type AIUsageStats struct {
	Calls            int                        `json:"calls"`
	PromptTokens     int64                      `json:"promptTokens"`
	CompletionTokens int64                      `json:"completionTokens"`
	TotalTokens      int64                      `json:"totalTokens"`
	CachedTokens     int64                      `json:"cachedTokens,omitempty"`
	LastAt           time.Time                  `json:"lastAt,omitempty"`
	ByModel          map[string]*AIUsageByModel `json:"byModel,omitempty"`
	Recent           []AICallLog                `json:"recent,omitempty"`
}

type AISessionMessage struct {
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	ToolCalls []string  `json:"toolCalls,omitempty"`
	At        time.Time `json:"at,omitempty"`
}

type AIChatSession struct {
	ID               string             `json:"id"`
	DeviceID         string             `json:"deviceId,omitempty"`
	Title            string             `json:"title"`
	Model            string             `json:"model,omitempty"`
	Mode             string             `json:"mode,omitempty"`
	Messages         []AISessionMessage `json:"messages"`
	PromptTokens     int                `json:"promptTokens"`
	CompletionTokens int                `json:"completionTokens"`
	TotalTokens      int                `json:"totalTokens"`
	Calls            int                `json:"calls"`
	CreatedAt        time.Time          `json:"createdAt"`
	UpdatedAt        time.Time          `json:"updatedAt"`
}

type AISessionBrief struct {
	ID               string    `json:"id"`
	DeviceID         string    `json:"deviceId,omitempty"`
	Title            string    `json:"title"`
	Model            string    `json:"model,omitempty"`
	Mode             string    `json:"mode,omitempty"`
	MessageCount     int       `json:"messageCount"`
	PromptTokens     int       `json:"promptTokens"`
	CompletionTokens int       `json:"completionTokens"`
	TotalTokens      int       `json:"totalTokens"`
	Calls            int       `json:"calls"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type SkillInfo struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Type           string    `json:"type"`
	File           string    `json:"file"`
	ItemCount      int       `json:"itemCount"`
	SourceCount    int       `json:"sourceCount"`
	URL            string    `json:"url,omitempty"`
	IncludeAdult   bool      `json:"includeAdult,omitempty"`
	TimeoutSec     int       `json:"timeoutSec,omitempty"`
	SiteCount      int       `json:"siteCount,omitempty"`
	AdultSiteCount int       `json:"adultSiteCount,omitempty"`
	ChannelCount   int       `json:"channelCount,omitempty"`
	EpgCount       int       `json:"epgCount,omitempty"`
	Version        string    `json:"version,omitempty"`
	Error          string    `json:"error,omitempty"`
	LoadedAt       time.Time `json:"loadedAt"`
}

// SiteOverride stores per-site management settings (keyed by site.Key).
type SiteOverride struct {
	Enabled bool   `json:"enabled"`
	Pinned  bool   `json:"pinned,omitempty"`
	Weight  int    `json:"weight,omitempty"`
	Note    string `json:"note,omitempty"`
	Updated string `json:"updatedAt,omitempty"`
}

type Favorite struct {
	TitleID string    `json:"titleId"`
	At      time.Time `json:"at"`
}

type Follow struct {
	TitleID          string    `json:"titleId"`
	DeviceID         string    `json:"deviceId,omitempty"`
	Title            string    `json:"title"`
	CreatedAt        time.Time `json:"createdAt"`
	LastEpisodeCount int       `json:"lastEpisodeCount,omitempty"`
	LastEpisodeName  string    `json:"lastEpisodeName,omitempty"`
	LastSourceCount  int       `json:"lastSourceCount,omitempty"`
	LastCheckedAt    time.Time `json:"lastCheckedAt,omitempty"`
	LastUpdateAt     time.Time `json:"lastUpdateAt,omitempty"`
	Unread           int       `json:"unread,omitempty"`
	LastMessage      string    `json:"lastMessage,omitempty"`
	AutoCache        bool      `json:"autoCache,omitempty"`
	AutoSubscribed   bool      `json:"autoSubscribed,omitempty"`
}

type SkipMark struct {
	DeviceID  string    `json:"deviceId"`
	TitleID   string    `json:"titleId"`
	IntroSec  float64   `json:"introSec"`
	OutroSec  float64   `json:"outroSec"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type MetaInfo struct {
	TMDBID        int       `json:"tmdbId,omitempty"`
	MediaType     string    `json:"mediaType,omitempty"`
	Poster        string    `json:"poster,omitempty"`
	Backdrop      string    `json:"backdrop,omitempty"`
	Overview      string    `json:"overview,omitempty"`
	Rating        float64   `json:"rating,omitempty"`
	Votes         int       `json:"votes,omitempty"`
	Genres        []string  `json:"genres,omitempty"`
	Regions       []string  `json:"regions,omitempty"`
	OriginalTitle string    `json:"originalTitle,omitempty"`
	Aliases       []string  `json:"aliases,omitempty"`
	ReleaseDate   string    `json:"releaseDate,omitempty"`
	ContentRating string    `json:"contentRating,omitempty"` // 内容分级，如 G / PG / R / TV-14 / 12+ 等
	Source        string    `json:"source,omitempty"`
	MissAt        time.Time `json:"missAt,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
}

type SubtitleRec struct {
	ID      string    `json:"id"`
	TitleID string    `json:"titleId"`
	Label   string    `json:"label"`
	Lang    string    `json:"lang,omitempty"`
	URL     string    `json:"url,omitempty"`
	File    string    `json:"file,omitempty"`
	Size    int       `json:"size,omitempty"`
	AddedAt time.Time `json:"addedAt"`
}

type DanmakuItem struct {
	Time  float64 `json:"time"`
	Text  string  `json:"text"`
	Mode  int     `json:"mode,omitempty"`
	Color string  `json:"color,omitempty"`
	Like  int     `json:"like,omitempty"`
}

type DanmakuCache struct {
	TitleID   string        `json:"titleId"`
	Episode   string        `json:"episode,omitempty"`
	Source    string        `json:"source,omitempty"`
	Items     []DanmakuItem `json:"items"`
	FetchedAt time.Time     `json:"fetchedAt"`
}

type DownloadTask struct {
	ID            string            `json:"id"`
	TitleID       string            `json:"titleId"`
	TitleName     string            `json:"titleName"`
	SourceID      string            `json:"sourceId"`
	SourceLabel   string            `json:"sourceLabel,omitempty"`
	EpisodeIndex  int               `json:"episodeIndex"`
	EpisodeName   string            `json:"episodeName,omitempty"`
	Kind          string            `json:"kind"`
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers,omitempty"`
	Dir           string            `json:"dir,omitempty"`
	File          string            `json:"file,omitempty"`
	Status        string            `json:"status"` // queued | running | done | error | canceled
	Auto          bool              `json:"auto,omitempty"`
	DoneSegments  int               `json:"doneSegments,omitempty"`
	TotalSegments int               `json:"totalSegments,omitempty"`
	Bytes         int64             `json:"bytes,omitempty"`
	TotalBytes    int64             `json:"totalBytes,omitempty"`
	Error         string            `json:"error,omitempty"`
	LocalRef      string            `json:"localRef,omitempty"`
	CreatedAt     time.Time         `json:"createdAt"`
	UpdatedAt     time.Time         `json:"updatedAt"`
}

type LiveVisit struct {
	ChannelID string    `json:"channelId"`
	At        time.Time `json:"at"`
}

type PlaylistItem struct {
	TitleID string    `json:"titleId"`
	AddedAt time.Time `json:"addedAt"`
}

type Playlist struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Items       []PlaylistItem `json:"items"`
	CreatedAt   time.Time      `json:"createdAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
}

type DBData struct {
	Settings   Settings                  `json:"settings"`
	Titles     map[string]*Title         `json:"titles"`
	Sources    map[string]*Source        `json:"sources"`
	Progress   map[string]*Progress      `json:"progress"`
	Skills     map[string]*SkillInfo     `json:"skills"`
	AIUsage    AIUsageStats              `json:"aiUsage"`
	AISessions map[string]*AIChatSession `json:"aiSessions,omitempty"`

	// user-space data (persisted to data/user.json)
	LiveFavorites map[string][]LiveVisit    `json:"liveFavorites"`
	LiveHistory   map[string][]LiveVisit    `json:"liveHistory"`
	Favorites     map[string][]Favorite     `json:"favorites,omitempty"`
	Playlists     map[string][]*Playlist    `json:"playlists,omitempty"`
	Follows       map[string]*Follow        `json:"follows,omitempty"`
	FollowOptOut  map[string]bool           `json:"followOptOut,omitempty"`
	Marks         map[string]*SkipMark      `json:"marks,omitempty"`
	Meta          map[string]*MetaInfo      `json:"meta,omitempty"`
	Subtitles     map[string][]*SubtitleRec `json:"subtitles,omitempty"`
	Downloads     map[string]*DownloadTask  `json:"downloads,omitempty"`
	Danmaku       map[string]*DanmakuCache  `json:"danmaku,omitempty"`
	SiteCfg       map[string]*SiteOverride  `json:"siteConfig,omitempty"`
}

type DB struct {
	mu          sync.RWMutex
	path        string
	dataDir     string
	data        DBData
	persistMu   sync.Mutex
	writeMu     sync.Mutex
	pending     map[string][]byte
	writeErrors map[string]error
	stopWriter  chan struct{}
	writerDone  chan struct{}
	closeOnce   sync.Once
}

type coreShard struct {
	Settings Settings                 `json:"settings"`
	Titles   map[string]*Title        `json:"titles"`
	Sources  map[string]*Source       `json:"sources"`
	Skills   map[string]*SkillInfo    `json:"skills"`
	SiteCfg  map[string]*SiteOverride `json:"siteConfig,omitempty"`
}

type progressShard struct {
	Progress map[string]*Progress `json:"progress"`
}

type aiShard struct {
	AIUsage    AIUsageStats              `json:"aiUsage"`
	AISessions map[string]*AIChatSession `json:"aiSessions,omitempty"`
}

type userShard struct {
	LiveFavorites map[string][]LiveVisit    `json:"liveFavorites"`
	LiveHistory   map[string][]LiveVisit    `json:"liveHistory"`
	Favorites     map[string][]Favorite     `json:"favorites,omitempty"`
	Playlists     map[string][]*Playlist    `json:"playlists,omitempty"`
	Follows       map[string]*Follow        `json:"follows,omitempty"`
	FollowOptOut  map[string]bool           `json:"followOptOut,omitempty"`
	Marks         map[string]*SkipMark      `json:"marks,omitempty"`
	Meta          map[string]*MetaInfo      `json:"meta,omitempty"`
	Subtitles     map[string][]*SubtitleRec `json:"subtitles,omitempty"`
	Downloads     map[string]*DownloadTask  `json:"downloads,omitempty"`
	Danmaku       map[string]*DanmakuCache  `json:"danmaku,omitempty"`
}

func newDBData() DBData {
	return DBData{
		Titles:        map[string]*Title{},
		Sources:       map[string]*Source{},
		Progress:      map[string]*Progress{},
		Skills:        map[string]*SkillInfo{},
		AISessions:    map[string]*AIChatSession{},
		LiveFavorites: map[string][]LiveVisit{},
		LiveHistory:   map[string][]LiveVisit{},
		Favorites:     map[string][]Favorite{},
		Playlists:     map[string][]*Playlist{},
		Follows:       map[string]*Follow{},
		FollowOptOut:  map[string]bool{},
		Marks:         map[string]*SkipMark{},
		Meta:          map[string]*MetaInfo{},
		Subtitles:     map[string][]*SubtitleRec{},
		Downloads:     map[string]*DownloadTask{},
		Danmaku:       map[string]*DanmakuCache{},
		SiteCfg:       map[string]*SiteOverride{},
	}
}

func OpenDB(path string) (*DB, error) {
	db := &DB{
		path: path, dataDir: filepath.Join(filepath.Dir(path), "data"), data: newDBData(),
		pending: map[string][]byte{}, writeErrors: map[string]error{},
		stopWriter: make(chan struct{}), writerDone: make(chan struct{}),
	}
	if err := db.loadFromDisk(); err != nil {
		return nil, err
	}
	go func() {
		defer close(db.writerDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := db.FlushPersistence(); err != nil {
					log.Printf("persistence: %v", err)
				}
			case <-db.stopWriter:
				return
			}
		}
	}()
	return db, nil
}

func (db *DB) loadFromDisk() error {
	data := newDBData()
	b, err := os.ReadFile(db.path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && (strings.TrimSpace(string(b)) == "" || strings.TrimSpace(string(b)) == "null" || !strings.HasPrefix(strings.TrimSpace(string(b)), "{")) {
		return fmt.Errorf("store 文件不是有效的数据对象")
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &data); err != nil {
			_ = os.WriteFile(db.path+".corrupt-"+time.Now().Format("20060102-150405"), b, 0644)
			return fmt.Errorf("store 文件损坏，已备份: %w", err)
		}
	}
	if data.Titles == nil {
		data.Titles = map[string]*Title{}
	}
	if data.Sources == nil {
		data.Sources = map[string]*Source{}
	}
	if data.Progress == nil {
		data.Progress = map[string]*Progress{}
	}
	if data.Skills == nil {
		data.Skills = map[string]*SkillInfo{}
	}
	if data.AISessions == nil {
		data.AISessions = map[string]*AIChatSession{}
	}
	if data.SiteCfg == nil {
		data.SiteCfg = map[string]*SiteOverride{}
	}
	var ps progressShard
	if exists, err := readShard(filepath.Join(db.dataDir, "progress.json"), &ps); err != nil {
		return err
	} else if exists && ps.Progress != nil {
		data.Progress = ps.Progress
	}
	var as aiShard
	if exists, err := readShard(filepath.Join(db.dataDir, "ai.json"), &as); err != nil {
		return err
	} else if exists {
		data.AIUsage = as.AIUsage
		if as.AISessions != nil {
			data.AISessions = as.AISessions
		}
	}
	var us userShard
	if exists, err := readShard(filepath.Join(db.dataDir, "user.json"), &us); err != nil {
		return err
	} else if exists {
		if us.LiveFavorites != nil {
			data.LiveFavorites = us.LiveFavorites
		}
		if us.LiveHistory != nil {
			data.LiveHistory = us.LiveHistory
		}
		if us.Favorites != nil {
			data.Favorites = us.Favorites
		}
		if us.Playlists != nil {
			data.Playlists = us.Playlists
		}
		if us.Follows != nil {
			data.Follows = us.Follows
		}
		if us.FollowOptOut != nil {
			data.FollowOptOut = us.FollowOptOut
		}
		if us.Marks != nil {
			data.Marks = us.Marks
		}
		if us.Meta != nil {
			data.Meta = us.Meta
		}
		if us.Subtitles != nil {
			data.Subtitles = us.Subtitles
		}
		if us.Downloads != nil {
			data.Downloads = us.Downloads
		}
		if us.Danmaku != nil {
			data.Danmaku = us.Danmaku
		}
	}
	if data.LiveFavorites == nil {
		data.LiveFavorites = map[string][]LiveVisit{}
	}
	if data.LiveHistory == nil {
		data.LiveHistory = map[string][]LiveVisit{}
	}
	if data.Favorites == nil {
		data.Favorites = map[string][]Favorite{}
	}
	if data.Playlists == nil {
		data.Playlists = map[string][]*Playlist{}
	}
	if data.Follows == nil {
		data.Follows = map[string]*Follow{}
	}
	if data.FollowOptOut == nil {
		data.FollowOptOut = map[string]bool{}
	}
	if data.Marks == nil {
		data.Marks = map[string]*SkipMark{}
	}
	if data.Meta == nil {
		data.Meta = map[string]*MetaInfo{}
	}
	if data.Subtitles == nil {
		data.Subtitles = map[string][]*SubtitleRec{}
	}
	if data.Downloads == nil {
		data.Downloads = map[string]*DownloadTask{}
	}
	if data.Danmaku == nil {
		data.Danmaku = map[string]*DanmakuCache{}
	}
	ensureTaskConfig(&data.Settings.Tasks)
	// Legacy dynamic titles (from versions before UpdatedAt existed) carry a zero
	// timestamp; backfill it from their latest progress entry or "now" so the
	// cleanup task does not purge them on the first run after an upgrade.
	backfilled := false
	latestProgress := map[string]time.Time{}
	for _, p := range data.Progress {
		if p == nil || p.TitleID == "" || p.UpdatedAt.IsZero() {
			continue
		}
		if p.UpdatedAt.After(latestProgress[p.TitleID]) {
			latestProgress[p.TitleID] = p.UpdatedAt
		}
	}
	now := time.Now()
	for _, t := range data.Titles {
		if t == nil || !t.Dynamic || !t.UpdatedAt.IsZero() {
			continue
		}
		if at, ok := latestProgress[t.ID]; ok && !at.IsZero() {
			t.UpdatedAt = at
		} else {
			t.UpdatedAt = now
		}
		backfilled = true
	}
	securityMigrated := migrateSecurityUsers(&data.Settings.Security)
	db.mu.Lock()
	db.data = data
	if backfilled || securityMigrated {
		db.saveCoreLocked()
	}
	db.mu.Unlock()
	return nil
}

// ReloadFromDisk replaces in-memory state from disk (used after restore).
func (db *DB) ReloadFromDisk() error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()
	if err := db.loadFromDisk(); err != nil {
		return err
	}
	db.persistMu.Lock()
	db.pending = map[string][]byte{}
	db.writeErrors = map[string]error{}
	db.persistMu.Unlock()
	return nil
}

func readShard(path string, value any) (bool, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if text := strings.TrimSpace(string(raw)); text == "" || text == "null" || !strings.HasPrefix(text, "{") {
		return false, fmt.Errorf("invalid data shard: %s", filepath.Base(path))
	}
	if err := json.Unmarshal(raw, value); err != nil {
		return false, fmt.Errorf("invalid %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

func atomicWrite(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp := path + ".tmp-" + fmt.Sprintf("%d", time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func (db *DB) enqueueLocked(path string, data []byte, err error) {
	db.persistMu.Lock()
	defer db.persistMu.Unlock()
	if db.pending == nil {
		db.pending = map[string][]byte{}
	}
	if db.writeErrors == nil {
		db.writeErrors = map[string]error{}
	}
	if err != nil {
		db.writeErrors[path] = err
		return
	}
	db.pending[path] = data
}

func (db *DB) saveCoreLocked() {
	cs := coreShard{Settings: db.data.Settings, Titles: db.data.Titles, Sources: db.data.Sources, Skills: db.data.Skills, SiteCfg: db.data.SiteCfg}
	b, err := json.MarshalIndent(&cs, "", "  ")
	db.enqueueLocked(db.path, b, err)
}

func (db *DB) saveProgressLocked() {
	b, err := json.Marshal(&progressShard{Progress: db.data.Progress})
	db.enqueueLocked(filepath.Join(db.dataDir, "progress.json"), b, err)
}

func (db *DB) saveAILocked() {
	b, err := json.Marshal(&aiShard{AIUsage: db.data.AIUsage, AISessions: db.data.AISessions})
	db.enqueueLocked(filepath.Join(db.dataDir, "ai.json"), b, err)
}

func (db *DB) saveUserLocked() {
	us := userShard{
		LiveFavorites: db.data.LiveFavorites, LiveHistory: db.data.LiveHistory,
		Favorites: db.data.Favorites, Playlists: db.data.Playlists, Follows: db.data.Follows, FollowOptOut: db.data.FollowOptOut, Marks: db.data.Marks,
		Meta: db.data.Meta, Subtitles: db.data.Subtitles, Downloads: db.data.Downloads, Danmaku: db.data.Danmaku,
	}
	b, err := json.Marshal(&us)
	db.enqueueLocked(filepath.Join(db.dataDir, "user.json"), b, err)
}

func (db *DB) FlushPersistence() error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()
	db.persistMu.Lock()
	pending := db.pending
	db.pending = map[string][]byte{}
	db.persistMu.Unlock()
	paths := make([]string, 0, len(pending))
	for path := range pending {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		data := pending[path]
		err := atomicWrite(path, data)
		db.persistMu.Lock()
		if err != nil {
			db.writeErrors[path] = fmt.Errorf("persist %s: %w", filepath.Base(path), err)
			if _, newer := db.pending[path]; !newer {
				db.pending[path] = data
			}
		} else {
			delete(db.writeErrors, path)
		}
		db.persistMu.Unlock()
	}
	return db.PersistenceError()
}

func (db *DB) PersistenceError() error {
	db.persistMu.Lock()
	defer db.persistMu.Unlock()
	var errs []error
	for _, err := range db.writeErrors {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (db *DB) SnapshotFiles() (map[string][]byte, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	values := map[string]any{
		"store.json":         coreShard{Settings: db.data.Settings, Titles: db.data.Titles, Sources: db.data.Sources, Skills: db.data.Skills, SiteCfg: db.data.SiteCfg},
		"data/progress.json": progressShard{Progress: db.data.Progress},
		"data/ai.json":       aiShard{AIUsage: db.data.AIUsage, AISessions: db.data.AISessions},
		"data/user.json":     userShard{LiveFavorites: db.data.LiveFavorites, LiveHistory: db.data.LiveHistory, Favorites: db.data.Favorites, Playlists: db.data.Playlists, Follows: db.data.Follows, FollowOptOut: db.data.FollowOptOut, Marks: db.data.Marks, Meta: db.data.Meta, Subtitles: db.data.Subtitles, Downloads: db.data.Downloads, Danmaku: db.data.Danmaku},
	}
	files := make(map[string][]byte, len(values))
	for name, value := range values {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		files[name] = data
	}
	return files, nil
}

// saveLocked persists every shard; hot paths use the section-specific helpers.
func (db *DB) saveLocked() {
	db.saveCoreLocked()
	db.saveProgressLocked()
	db.saveAILocked()
	db.saveUserLocked()
}

func (db *DB) Save() error {
	db.mu.Lock()
	db.saveLocked()
	db.mu.Unlock()
	return db.FlushPersistence()
}

func (db *DB) Close() error {
	if db.stopWriter != nil {
		db.closeOnce.Do(func() { close(db.stopWriter) })
		<-db.writerDone
	}
	return db.Save()
}

func (db *DB) GetAIConfig() AIConfig {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.data.Settings.AI
}

func (db *DB) SetAIConfig(c AIConfig) {
	db.mu.Lock()
	db.data.Settings.AI = c
	db.saveCoreLocked()
	db.mu.Unlock()
}

func (db *DB) GetTitle(id string) *Title {
	db.mu.RLock()
	defer db.mu.RUnlock()
	t := db.data.Titles[id]
	if t == nil {
		return nil
	}
	cp := *t
	cp.Tags = append([]string(nil), t.Tags...)
	cp.Genres = append([]string(nil), t.Genres...)
	cp.Regions = append([]string(nil), t.Regions...)
	return &cp
}

func (db *DB) GetSource(id string) *Source {
	db.mu.RLock()
	defer db.mu.RUnlock()
	s := db.data.Sources[id]
	if s == nil {
		return nil
	}
	cp := *s
	if s.Headers != nil {
		cp.Headers = make(map[string]string, len(s.Headers))
		for k, v := range s.Headers {
			cp.Headers[k] = v
		}
	}
	cp.Episodes = append([]Episode(nil), s.Episodes...)
	if s.LastProbe != nil {
		lp := *s.LastProbe
		cp.LastProbe = &lp
	}
	if s.Stats.LastClientProbe != nil {
		lc := *s.Stats.LastClientProbe
		cp.Stats.LastClientProbe = &lc
	}
	return &cp
}

func (db *DB) SourcesForTitle(titleID string) []*Source {
	db.mu.RLock()
	defer db.mu.RUnlock()
	var out []*Source
	for _, s := range db.data.Sources {
		if s.TitleID == titleID {
			cp := *s
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (db *DB) TitlesSorted() []*Title {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]*Title, 0, len(db.data.Titles))
	for _, t := range db.data.Titles {
		if t.Dynamic {
			continue
		}
		cp := *t
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Year != out[j].Year {
			return out[i].Year > out[j].Year
		}
		return out[i].Title < out[j].Title
	})
	return out
}

func (db *DB) Counts() (titles, sources, skills int) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	for _, t := range db.data.Titles {
		if !t.Dynamic {
			titles++
		}
	}
	return titles, len(db.data.Sources), len(db.data.Skills)
}

// ReplaceDynamicTitle stores a search-comparison title and replaces its generated sources.
func (db *DB) ReplaceDynamicTitle(t *Title, srcs []*Source) {
	db.mu.Lock()
	defer db.mu.Unlock()
	// Remove old generated sources, including dynamic search sources, for this title.
	for id, s := range db.data.Sources {
		if s.TitleID == t.ID && (s.SkillID == xptvSearchSkillID || strings.HasPrefix(id, t.ID+"#")) {
			delete(db.data.Sources, id)
		}
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = time.Now()
	}
	db.data.Titles[t.ID] = t
	for _, s := range srcs {
		db.data.Sources[s.ID] = s
	}
	db.saveCoreLocked()
}

// ReplaceHotTitles atomically stores the refreshed online trending titles and
// prunes stale hot titles unless the user still references them.
func (db *DB) ReplaceHotTitles(titles []*Title, sourcesByTitle map[string][]*Source) int {
	db.mu.Lock()
	defer db.mu.Unlock()
	keep := make(map[string]bool, len(titles))
	for _, t := range titles {
		if t == nil || t.ID == "" {
			continue
		}
		if t.UpdatedAt.IsZero() {
			t.UpdatedAt = time.Now()
		}
		keep[t.ID] = true
		old := map[string]*Source{}
		for id, s := range db.data.Sources {
			if s.TitleID == t.ID {
				old[id] = s
				delete(db.data.Sources, id)
			}
		}
		db.data.Titles[t.ID] = t
		for _, s := range sourcesByTitle[t.ID] {
			if prev := old[s.ID]; prev != nil {
				s.Stats = prev.Stats
				s.BitrateKbps = prev.BitrateKbps
				if prev.LastProbe != nil {
					lp := *prev.LastProbe
					s.LastProbe = &lp
				}
			}
			db.data.Sources[s.ID] = s
		}
	}
	removed := 0
	userChanged := false
	for id, t := range db.data.Titles {
		if keep[id] {
			continue
		}
		if t.SkillID != hotSkillID && !strings.HasPrefix(id, hotTitlePrefix) {
			continue
		}
		if db.hotTitleReferencedLocked(id) {
			continue
		}
		delete(db.data.Titles, id)
		delete(db.data.Meta, id)
		delete(db.data.Subtitles, id)
		delete(db.data.Danmaku, id)
		removed++
		userChanged = true
	}
	for id, s := range db.data.Sources {
		if _, ok := db.data.Titles[s.TitleID]; !ok {
			delete(db.data.Sources, id)
		}
	}
	if userChanged {
		db.saveLocked()
	} else {
		db.saveCoreLocked()
	}
	return removed
}

func (db *DB) hotTitleReferencedLocked(titleID string) bool {
	for _, p := range db.data.Progress {
		if p.TitleID == titleID {
			return true
		}
	}
	for _, f := range db.data.Follows {
		if f.TitleID == titleID {
			return true
		}
	}
	for _, list := range db.data.Favorites {
		for _, f := range list {
			if f.TitleID == titleID {
				return true
			}
		}
	}
	for _, list := range db.data.Playlists {
		for _, pl := range list {
			if pl == nil {
				continue
			}
			for _, it := range pl.Items {
				if it.TitleID == titleID {
					return true
				}
			}
		}
	}
	for _, m := range db.data.Marks {
		if m.TitleID == titleID {
			return true
		}
	}
	for _, d := range db.data.Downloads {
		if d.TitleID == titleID {
			return true
		}
	}
	for _, list := range db.data.Subtitles {
		for _, sr := range list {
			if sr.TitleID == titleID {
				return true
			}
		}
	}
	return false
}

// HotTitleIDs returns persisted online hot titles ordered by cross-site reach
// for instant rendering after a restart before the background refresh lands.
func (db *DB) HotTitleIDs() []string {
	db.mu.RLock()
	defer db.mu.RUnlock()
	type entry struct {
		id      string
		sites   int
		sources int
		updated time.Time
	}
	hot := map[string]*entry{}
	for id, t := range db.data.Titles {
		if t.SkillID != hotSkillID && !strings.HasPrefix(id, hotTitlePrefix) {
			continue
		}
		hot[id] = &entry{id: id, updated: t.UpdatedAt}
	}
	siteSets := map[string]map[string]struct{}{}
	for _, s := range db.data.Sources {
		e := hot[s.TitleID]
		if e == nil || !s.Enabled || !s.InSkill {
			continue
		}
		e.sources++
		set := siteSets[s.TitleID]
		if set == nil {
			set = map[string]struct{}{}
			siteSets[s.TitleID] = set
		}
		key := strings.TrimSpace(s.SiteKey)
		if key == "" {
			key = s.ID
		}
		set[key] = struct{}{}
	}
	list := make([]*entry, 0, len(hot))
	for id, e := range hot {
		e.sites = len(siteSets[id])
		if e.sources == 0 {
			continue
		}
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].sites != list[j].sites {
			return list[i].sites > list[j].sites
		}
		if list[i].sources != list[j].sources {
			return list[i].sources > list[j].sources
		}
		if !list[i].updated.Equal(list[j].updated) {
			return list[i].updated.After(list[j].updated)
		}
		return list[i].id < list[j].id
	})
	ids := make([]string, 0, len(list))
	for _, e := range list {
		ids = append(ids, e.id)
	}
	return ids
}

func progressKey(deviceID, titleID string) string { return deviceID + "|" + titleID }

func (db *DB) UpsertProgress(p Progress) {
	db.mu.Lock()
	p.UpdatedAt = time.Now()
	cp := p
	db.data.Progress[progressKey(p.DeviceID, p.TitleID)] = &cp
	db.saveProgressLocked()
	db.mu.Unlock()
}

func (db *DB) GetProgress(deviceID, titleID string) *Progress {
	db.mu.RLock()
	defer db.mu.RUnlock()
	p := db.data.Progress[progressKey(deviceID, titleID)]
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func (db *DB) ProgressForDevice(deviceID string) []*Progress {
	db.mu.RLock()
	defer db.mu.RUnlock()
	var out []*Progress
	for _, p := range db.data.Progress {
		if p.DeviceID == deviceID {
			cp := *p
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (db *DB) DeleteProgress(deviceID, titleID string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	k := progressKey(deviceID, titleID)
	if _, ok := db.data.Progress[k]; !ok {
		return false
	}
	delete(db.data.Progress, k)
	db.saveProgressLocked()
	return true
}

// PurgeDeviceData removes every personal record stored under a sync device ID.
func (db *DB) PurgeDeviceData(deviceID string) {
	if deviceID == "" {
		return
	}
	prefix := deviceID + "|"
	db.mu.Lock()
	defer db.mu.Unlock()
	progressChanged, userChanged, aiChanged := false, false, false
	for k, p := range db.data.Progress {
		if strings.HasPrefix(k, prefix) || (p != nil && p.DeviceID == deviceID) {
			delete(db.data.Progress, k)
			progressChanged = true
		}
	}
	for k, f := range db.data.Follows {
		if strings.HasPrefix(k, prefix) || (f != nil && f.DeviceID == deviceID) {
			delete(db.data.Follows, k)
			userChanged = true
		}
	}
	for k := range db.data.FollowOptOut {
		if strings.HasPrefix(k, prefix) {
			delete(db.data.FollowOptOut, k)
			userChanged = true
		}
	}
	for k := range db.data.Marks {
		if strings.HasPrefix(k, prefix) {
			delete(db.data.Marks, k)
			userChanged = true
		}
	}
	if _, ok := db.data.LiveFavorites[deviceID]; ok {
		delete(db.data.LiveFavorites, deviceID)
		userChanged = true
	}
	if _, ok := db.data.LiveHistory[deviceID]; ok {
		delete(db.data.LiveHistory, deviceID)
		userChanged = true
	}
	if _, ok := db.data.Favorites[deviceID]; ok {
		delete(db.data.Favorites, deviceID)
		userChanged = true
	}
	if _, ok := db.data.Playlists[deviceID]; ok {
		delete(db.data.Playlists, deviceID)
		userChanged = true
	}
	for id, s := range db.data.AISessions {
		if s != nil && s.DeviceID == deviceID {
			delete(db.data.AISessions, id)
			aiChanged = true
		}
	}
	if progressChanged {
		db.saveProgressLocked()
	}
	if aiChanged {
		db.saveAILocked()
	}
	if userChanged {
		db.saveUserLocked()
	}
}

// RecordProbe updates a source's client-probe statistics.
func (db *DB) RecordProbe(sourceID string, p ClientProbe) {
	db.mu.Lock()
	defer db.mu.Unlock()
	s := db.data.Sources[sourceID]
	if s == nil {
		return
	}
	s.Stats.Attempts++
	if p.OK {
		s.Stats.OK++
		s.Stats.SumKbps += int64(p.Kbps)
		s.Stats.SumTTFBMs += int64(p.TTFBMs)
	}
	cp := p
	s.Stats.LastClientProbe = &cp
	db.saveCoreLocked()
}

func (db *DB) RecordServerProbe(sourceID string, p ClientProbe) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if s := db.data.Sources[sourceID]; s != nil {
		cp := p
		s.LastProbe = &cp
		db.saveCoreLocked()
	}
}

func (db *DB) RecordSessionStats(sourceID string, stalls int) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if s := db.data.Sources[sourceID]; s != nil {
		s.Stats.Sessions++
		s.Stats.Stalls += stalls
		db.saveCoreLocked()
	}
}

func (db *DB) UpdateSettingsAI(fn func(*AIConfig)) AIConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	fn(&db.data.Settings.AI)
	db.saveCoreLocked()
	return db.data.Settings.AI
}

func (db *DB) AllSources() []*Source {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]*Source, 0, len(db.data.Sources))
	for _, s := range db.data.Sources {
		cp := *s
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (db *DB) SkillsList() []*SkillInfo {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]*SkillInfo, 0, len(db.data.Skills))
	for _, s := range db.data.Skills {
		cp := *s
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ---------- AI usage & sessions ----------

func (db *DB) RecordAICall(rec AICallLog) {
	if rec.At.IsZero() {
		rec.At = time.Now()
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	st := &db.data.AIUsage
	st.Calls++
	st.PromptTokens += int64(rec.PromptTokens)
	st.CompletionTokens += int64(rec.CompletionTokens)
	st.TotalTokens += int64(rec.TotalTokens)
	st.CachedTokens += int64(rec.CachedTokens)
	st.LastAt = rec.At
	if st.ByModel == nil {
		st.ByModel = map[string]*AIUsageByModel{}
	}
	name := rec.Model
	if name == "" {
		name = "未命名模型"
	}
	m := st.ByModel[name]
	if m == nil {
		m = &AIUsageByModel{}
		st.ByModel[name] = m
	}
	m.Calls++
	m.PromptTokens += int64(rec.PromptTokens)
	m.CompletionTokens += int64(rec.CompletionTokens)
	m.TotalTokens += int64(rec.TotalTokens)
	recent := make([]AICallLog, 0, len(st.Recent)+1)
	recent = append(recent, rec)
	recent = append(recent, st.Recent...)
	if len(recent) > 60 {
		recent = recent[:60]
	}
	st.Recent = recent
	db.saveAILocked()
}

func (db *DB) GetAIUsage() AIUsageStats {
	db.mu.RLock()
	defer db.mu.RUnlock()
	src := db.data.AIUsage
	out := src
	out.Recent = append([]AICallLog(nil), src.Recent...)
	if src.ByModel != nil {
		out.ByModel = make(map[string]*AIUsageByModel, len(src.ByModel))
		for k, v := range src.ByModel {
			cp := *v
			out.ByModel[k] = &cp
		}
	}
	return out
}

func (db *DB) SaveAISession(s *AIChatSession) {
	if s == nil || strings.TrimSpace(s.ID) == "" {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.AISessions == nil {
		db.data.AISessions = map[string]*AIChatSession{}
	}
	cp := *s
	cp.Messages = append([]AISessionMessage(nil), s.Messages...)
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	cp.UpdatedAt = time.Now()
	db.data.AISessions[cp.ID] = &cp
	if len(db.data.AISessions) > 120 {
		type pair struct {
			id string
			at time.Time
		}
		list := make([]pair, 0, len(db.data.AISessions))
		for id, x := range db.data.AISessions {
			list = append(list, pair{id: id, at: x.UpdatedAt})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].at.Before(list[j].at) })
		for i := 0; i < len(list)-120; i++ {
			delete(db.data.AISessions, list[i].id)
		}
	}
	db.saveAILocked()
}

func (db *DB) GetAISession(id string) *AIChatSession {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	s := db.data.AISessions[id]
	if s == nil {
		return nil
	}
	cp := *s
	cp.Messages = append([]AISessionMessage(nil), s.Messages...)
	return &cp
}

func (db *DB) ListAISessions() []AISessionBrief {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]AISessionBrief, 0, len(db.data.AISessions))
	for _, s := range db.data.AISessions {
		out = append(out, AISessionBrief{
			ID: s.ID, DeviceID: s.DeviceID, Title: s.Title, Model: s.Model, Mode: s.Mode,
			MessageCount: len(s.Messages), PromptTokens: s.PromptTokens,
			CompletionTokens: s.CompletionTokens, TotalTokens: s.TotalTokens,
			Calls: s.Calls, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (db *DB) DeleteAISession(id string) bool {
	id = strings.TrimSpace(id)
	db.mu.Lock()
	defer db.mu.Unlock()
	if _, ok := db.data.AISessions[id]; !ok {
		return false
	}
	delete(db.data.AISessions, id)
	db.saveAILocked()
	return true
}

// ---------- tasks & hot helpers ----------

func (db *DB) GetTasks() TaskConfig {
	db.mu.RLock()
	defer db.mu.RUnlock()
	c := db.data.Settings.Tasks
	c.Items = append([]TaskItem(nil), c.Items...)
	ensureTaskConfig(&c)
	return c
}

func (db *DB) UpdateTasks(fn func(*TaskConfig)) TaskConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	ensureTaskConfig(&db.data.Settings.Tasks)
	fn(&db.data.Settings.Tasks)
	ensureTaskConfig(&db.data.Settings.Tasks)
	db.data.Settings.Tasks.UpdatedAt = time.Now().Format(time.RFC3339)
	db.saveCoreLocked()
	c := db.data.Settings.Tasks
	c.Items = append([]TaskItem(nil), c.Items...)
	return c
}

func (db *DB) AllProgress() []*Progress {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]*Progress, 0, len(db.data.Progress))
	for _, p := range db.data.Progress {
		cp := *p
		out = append(out, &cp)
	}
	return out
}

func (db *DB) RecentDynamicTitles(limit int) []*Title {
	db.mu.RLock()
	defer db.mu.RUnlock()
	var out []*Title
	for _, t := range db.data.Titles {
		if !t.Dynamic {
			continue
		}
		cp := *t
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (db *DB) CleanupDynamicTitles(cutoff time.Time) (titles, sources, progress int) {
	db.mu.Lock()
	defer db.mu.Unlock()
	gone := map[string]bool{}
	stamped := false
	for id, t := range db.data.Titles {
		if !t.Dynamic {
			continue
		}
		if t.UpdatedAt.IsZero() {
			// Unknown age: keep the title and stamp it so it is never purged by accident.
			t.UpdatedAt = time.Now()
			stamped = true
			continue
		}
		if t.UpdatedAt.Before(cutoff) {
			delete(db.data.Titles, id)
			gone[id] = true
			titles++
		}
	}
	for id, s := range db.data.Sources {
		_, titleOK := db.data.Titles[s.TitleID]
		if gone[s.TitleID] || !titleOK {
			delete(db.data.Sources, id)
			sources++
		}
	}
	for k, p := range db.data.Progress {
		if gone[p.TitleID] {
			delete(db.data.Progress, k)
			progress++
		}
	}
	for id, f := range db.data.Follows {
		if gone[f.TitleID] {
			delete(db.data.Follows, id)
		}
	}
	for key := range db.data.FollowOptOut {
		if i := strings.LastIndex(key, "|"); i >= 0 && gone[key[i+1:]] {
			delete(db.data.FollowOptOut, key)
		}
	}
	for key, list := range db.data.Favorites {
		kept := list[:0]
		for _, f := range list {
			if !gone[f.TitleID] {
				kept = append(kept, f)
			}
		}
		db.data.Favorites[key] = kept
	}
	for tid := range gone {
		if _, exists := db.data.Titles[tid]; !exists {
			delete(db.data.Meta, tid)
			delete(db.data.Subtitles, tid)
		}
	}
	if titles > 0 || sources > 0 || progress > 0 || stamped {
		db.saveLocked()
	}
	return
}

func (db *DB) CleanupProgress(cutoff time.Time) int {
	db.mu.Lock()
	defer db.mu.Unlock()
	removed := 0
	for k, p := range db.data.Progress {
		if p.UpdatedAt.Before(cutoff) {
			delete(db.data.Progress, k)
			removed++
		}
	}
	if removed > 0 {
		db.saveProgressLocked()
	}
	return removed
}

// ---------- settings sections ----------

func migrateSecurityUsers(sec *SecurityConfig) bool {
	changed := false
	if sec.Users == nil {
		sec.Users = map[string]*UserAccount{}
	}
	for key, u := range sec.Users {
		if u == nil {
			delete(sec.Users, key)
			changed = true
			continue
		}
		if u.Username != key {
			u.Username = key
			changed = true
		}
		if u.Role != UserRoleAdmin && u.Role != UserRoleUser {
			u.Role = UserRoleUser
			changed = true
		}
	}
	if len(sec.Users) == 0 && sec.PasswordHash != "" && validAuthUsername(sec.Username) {
		created := sec.UpdatedAt
		sec.Users[sec.Username] = &UserAccount{
			Username: sec.Username, Salt: sec.Salt, PasswordHash: sec.PasswordHash,
			Role: UserRoleAdmin, CreatedAt: created, UpdatedAt: created,
		}
		changed = true
	}
	return changed
}

func cloneSecurity(c SecurityConfig) SecurityConfig {
	c.AllowedOrigins = append([]string(nil), c.AllowedOrigins...)
	if c.RevokedTokens != nil {
		m := make(map[string]int64, len(c.RevokedTokens))
		for key, expires := range c.RevokedTokens {
			m[key] = expires
		}
		c.RevokedTokens = m
	}
	if c.LoginBans != nil {
		m := make(map[string]int64, len(c.LoginBans))
		for ip, until := range c.LoginBans {
			m[ip] = until
		}
		c.LoginBans = m
	}
	if c.Users != nil {
		users := make(map[string]*UserAccount, len(c.Users))
		for name, u := range c.Users {
			if u == nil {
				continue
			}
			cp := *u
			users[name] = &cp
		}
		c.Users = users
	}
	return c
}

func (db *DB) GetSecurity() SecurityConfig {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return cloneSecurity(db.data.Settings.Security)
}

func (db *DB) UpdateSecurity(fn func(*SecurityConfig)) SecurityConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	fn(&db.data.Settings.Security)
	migrateSecurityUsers(&db.data.Settings.Security)
	db.data.Settings.Security.UpdatedAt = time.Now().Format(time.RFC3339)
	db.saveCoreLocked()
	return cloneSecurity(db.data.Settings.Security)
}

func (db *DB) GetPlayback() PlaybackConfig {
	db.mu.RLock()
	defer db.mu.RUnlock()
	c := db.data.Settings.Playback
	c.AdBlockRules = append([]string(nil), c.AdBlockRules...)
	c.AdBlockWhitelist = append([]string(nil), c.AdBlockWhitelist...)
	return c
}

func (db *DB) UpdatePlayback(fn func(*PlaybackConfig)) PlaybackConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	fn(&db.data.Settings.Playback)
	db.data.Settings.Playback.UpdatedAt = time.Now().Format(time.RFC3339)
	db.saveCoreLocked()
	c := db.data.Settings.Playback
	c.AdBlockRules = append([]string(nil), c.AdBlockRules...)
	c.AdBlockWhitelist = append([]string(nil), c.AdBlockWhitelist...)
	return c
}

func (db *DB) GetHotCategories() []string {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return normalizeHotCategoryOrder(db.data.Settings.HotCategories)
}

func (db *DB) SetHotCategories(order []string) []string {
	normalized := normalizeHotCategoryOrder(order)
	db.mu.Lock()
	defer db.mu.Unlock()
	db.data.Settings.HotCategories = append([]string(nil), normalized...)
	db.saveCoreLocked()
	return normalized
}

func (db *DB) GetMetaConfig() MetaConfig {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.data.Settings.Meta
}

func (db *DB) UpdateMetaConfig(fn func(*MetaConfig)) MetaConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	fn(&db.data.Settings.Meta)
	db.data.Settings.Meta.UpdatedAt = time.Now().Format(time.RFC3339)
	db.saveCoreLocked()
	return db.data.Settings.Meta
}

func (db *DB) GetNotify() NotifyConfig {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.data.Settings.Notify
}

func (db *DB) UpdateNotify(fn func(*NotifyConfig)) NotifyConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	fn(&db.data.Settings.Notify)
	db.data.Settings.Notify.UpdatedAt = time.Now().Format(time.RFC3339)
	db.saveCoreLocked()
	return db.data.Settings.Notify
}

func (db *DB) GetVipConfig() VipConfig {
	db.mu.RLock()
	defer db.mu.RUnlock()
	c := db.data.Settings.Vip
	c.Platforms = vipClonePlatforms(c.Platforms)
	c.Lines = vipCloneLines(c.Lines)
	return c
}

func (db *DB) UpdateVipConfig(fn func(*VipConfig)) VipConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	fn(&db.data.Settings.Vip)
	db.data.Settings.Vip.UpdatedAt = time.Now().Format(time.RFC3339)
	db.saveCoreLocked()
	c := db.data.Settings.Vip
	c.Platforms = vipClonePlatforms(c.Platforms)
	c.Lines = vipCloneLines(c.Lines)
	return c
}

func (db *DB) ResetVipConfig() VipConfig {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.data.Settings.Vip = VipConfig{}
	db.saveCoreLocked()
	return db.data.Settings.Vip
}

// ---------- site overrides ----------

func (db *DB) GetSiteOverride(key string) (SiteOverride, bool) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	o := db.data.SiteCfg[key]
	if o == nil {
		return SiteOverride{}, false
	}
	return *o, true
}

func (db *DB) AllSiteOverrides() map[string]SiteOverride {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make(map[string]SiteOverride, len(db.data.SiteCfg))
	for k, v := range db.data.SiteCfg {
		out[k] = *v
	}
	return out
}

func (db *DB) SetSiteOverride(key string, o SiteOverride) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.SiteCfg == nil {
		db.data.SiteCfg = map[string]*SiteOverride{}
	}
	o.Updated = time.Now().Format(time.RFC3339)
	db.data.SiteCfg[key] = &o
	db.saveCoreLocked()
}

func (db *DB) SetSiteOverrides(items map[string]SiteOverride) {
	if len(items) == 0 {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.SiteCfg == nil {
		db.data.SiteCfg = map[string]*SiteOverride{}
	}
	now := time.Now().Format(time.RFC3339)
	for key, o := range items {
		o.Updated = now
		cp := o
		db.data.SiteCfg[key] = &cp
	}
	db.saveCoreLocked()
}

func (db *DB) DeleteSiteOverride(key string) {
	db.mu.Lock()
	defer db.mu.Unlock()
	delete(db.data.SiteCfg, key)
	db.saveCoreLocked()
}

// ---------- live preferences ----------

const (
	maxLiveFavorites = 500
	maxLiveHistory   = 50
)

var errLiveFavoritesFull = errors.New("直播收藏已达上限（500 个）")

func (db *DB) LiveFavoritesFor(deviceID string) []LiveVisit {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return append([]LiveVisit{}, db.data.LiveFavorites[deviceID]...)
}

func (db *DB) LiveHistoryFor(deviceID string) []LiveVisit {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return append([]LiveVisit{}, db.data.LiveHistory[deviceID]...)
}

// AddLiveFavorite is idempotent and never evicts an existing favorite.
func (db *DB) AddLiveFavorite(deviceID, channelID string) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if deviceID == "" || channelID == "" {
		return errors.New("缺少 deviceId 或 channelId")
	}
	list := db.data.LiveFavorites[deviceID]
	for _, visit := range list {
		if visit.ChannelID == channelID {
			return nil
		}
	}
	if len(list) >= maxLiveFavorites {
		return errLiveFavoritesFull
	}
	if db.data.LiveFavorites == nil {
		db.data.LiveFavorites = map[string][]LiveVisit{}
	}
	db.data.LiveFavorites[deviceID] = append([]LiveVisit{{ChannelID: channelID, At: time.Now()}}, list...)
	db.saveUserLocked()
	return nil
}

func (db *DB) RemoveLiveFavorite(deviceID, channelID string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	list := db.data.LiveFavorites[deviceID]
	out, found := removeLiveVisit(list, channelID)
	if found {
		if len(out) == 0 {
			delete(db.data.LiveFavorites, deviceID)
		} else {
			db.data.LiveFavorites[deviceID] = out
		}
		db.saveUserLocked()
	}
	return found
}

func (db *DB) RecordLiveHistory(deviceID, channelID string) {
	if deviceID == "" || channelID == "" {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.LiveHistory == nil {
		db.data.LiveHistory = map[string][]LiveVisit{}
	}
	out := make([]LiveVisit, 1, maxLiveHistory)
	out[0] = LiveVisit{ChannelID: channelID, At: time.Now()}
	seen := map[string]bool{channelID: true}
	for _, visit := range db.data.LiveHistory[deviceID] {
		if seen[visit.ChannelID] {
			continue
		}
		out = append(out, visit)
		seen[visit.ChannelID] = true
		if len(out) == maxLiveHistory {
			break
		}
	}
	db.data.LiveHistory[deviceID] = out
	db.saveUserLocked()
}

// removeLiveVisit is called only while holding db.mu exclusively.
func removeLiveVisit(list []LiveVisit, channelID string) ([]LiveVisit, bool) {
	out := list[:0]
	found := false
	for _, visit := range list {
		if visit.ChannelID == channelID {
			found = true
			continue
		}
		out = append(out, visit)
	}
	return out, found
}

func (db *DB) RemoveLiveHistory(deviceID, channelID string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	out, found := removeLiveVisit(db.data.LiveHistory[deviceID], channelID)
	if found {
		if len(out) == 0 {
			delete(db.data.LiveHistory, deviceID)
		} else {
			db.data.LiveHistory[deviceID] = out
		}
		db.saveUserLocked()
	}
	return found
}

func (db *DB) ClearLiveHistory(deviceID string) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if _, exists := db.data.LiveHistory[deviceID]; exists {
		delete(db.data.LiveHistory, deviceID)
		db.saveUserLocked()
	}
}

// ---------- favorites ----------

func (db *DB) FavoritesFor(deviceID string) []Favorite {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return append([]Favorite(nil), db.data.Favorites[deviceID]...)
}

func (db *DB) AddFavorite(deviceID, titleID string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Favorites == nil {
		db.data.Favorites = map[string][]Favorite{}
	}
	for _, f := range db.data.Favorites[deviceID] {
		if f.TitleID == titleID {
			return false
		}
	}
	db.data.Favorites[deviceID] = append([]Favorite{{TitleID: titleID, At: time.Now()}}, db.data.Favorites[deviceID]...)
	db.saveUserLocked()
	return true
}

func (db *DB) RemoveFavorite(deviceID, titleID string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	list := db.data.Favorites[deviceID]
	out := list[:0]
	found := false
	for _, f := range list {
		if f.TitleID == titleID {
			found = true
			continue
		}
		out = append(out, f)
	}
	if found {
		db.data.Favorites[deviceID] = out
		db.saveUserLocked()
	}
	return found
}

// ---------- follows ----------

func followKey(deviceID, titleID string) string { return deviceID + "|" + titleID }

func (db *DB) FollowsFor(deviceID string) []*Follow {
	db.mu.RLock()
	defer db.mu.RUnlock()
	var out []*Follow
	for _, f := range db.data.Follows {
		if f.DeviceID == deviceID {
			cp := *f
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt().After(out[j].UpdatedAt()) })
	return out
}

func (f *Follow) UpdatedAt() time.Time {
	if !f.LastUpdateAt.IsZero() {
		return f.LastUpdateAt
	}
	return f.CreatedAt
}

func (db *DB) AllFollows() []*Follow {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]*Follow, 0, len(db.data.Follows))
	for _, f := range db.data.Follows {
		cp := *f
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (db *DB) GetFollow(deviceID, titleID string) *Follow {
	db.mu.RLock()
	defer db.mu.RUnlock()
	f := db.data.Follows[followKey(deviceID, titleID)]
	if f == nil {
		return nil
	}
	cp := *f
	return &cp
}

func (db *DB) SaveFollow(f *Follow) {
	if f == nil || f.TitleID == "" {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Follows == nil {
		db.data.Follows = map[string]*Follow{}
	}
	cp := *f
	db.data.Follows[followKey(f.DeviceID, f.TitleID)] = &cp
	db.saveUserLocked()
}

func (db *DB) FollowOptedOut(deviceID, titleID string) bool {
	if deviceID == "" || titleID == "" {
		return false
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.data.FollowOptOut[followKey(deviceID, titleID)]
}

func (db *DB) SetFollowOptOut(deviceID, titleID string, out bool) {
	if deviceID == "" || titleID == "" {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.FollowOptOut == nil {
		db.data.FollowOptOut = map[string]bool{}
	}
	k := followKey(deviceID, titleID)
	if out {
		db.data.FollowOptOut[k] = true
	} else {
		delete(db.data.FollowOptOut, k)
	}
	db.saveUserLocked()
}

func (db *DB) DeleteFollow(deviceID, titleID string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	k := followKey(deviceID, titleID)
	if _, ok := db.data.Follows[k]; !ok {
		return false
	}
	delete(db.data.Follows, k)
	db.saveUserLocked()
	return true
}

// UpdateFollowByTitle applies fn to every follow entry for a title across devices.
func (db *DB) UpdateFollowByTitle(titleID string, fn func(*Follow)) {
	db.mu.Lock()
	defer db.mu.Unlock()
	changed := false
	for _, f := range db.data.Follows {
		if f.TitleID == titleID {
			fn(f)
			changed = true
		}
	}
	if changed {
		db.saveUserLocked()
	}
}

// ---------- skip marks ----------

func markKey(deviceID, titleID string) string { return deviceID + "|" + titleID }

func (db *DB) GetMark(deviceID, titleID string) *SkipMark {
	db.mu.RLock()
	defer db.mu.RUnlock()
	m := db.data.Marks[markKey(deviceID, titleID)]
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}

func (db *DB) SaveMark(m SkipMark) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Marks == nil {
		db.data.Marks = map[string]*SkipMark{}
	}
	cp := m
	cp.UpdatedAt = time.Now()
	db.data.Marks[markKey(m.DeviceID, m.TitleID)] = &cp
	db.saveUserLocked()
}

func (db *DB) DeleteMark(deviceID, titleID string) {
	db.mu.Lock()
	defer db.mu.Unlock()
	delete(db.data.Marks, markKey(deviceID, titleID))
	db.saveUserLocked()
}

// ---------- metadata ----------

func (db *DB) GetMetaInfo(titleID string) *MetaInfo {
	db.mu.RLock()
	defer db.mu.RUnlock()
	m := db.data.Meta[titleID]
	if m == nil {
		return nil
	}
	cp := *m
	cp.Genres = append([]string(nil), m.Genres...)
	cp.Regions = append([]string(nil), m.Regions...)
	cp.Aliases = append([]string(nil), m.Aliases...)
	return &cp
}

func (db *DB) SaveMetaInfo(titleID string, m *MetaInfo) {
	if m == nil {
		return
	}
	db.mu.Lock()
	db.data.Meta[titleID] = m
	// Apply key fields onto stored title for filtering/cards.
	if t := db.data.Titles[titleID]; t != nil {
		if m.Poster != "" {
			t.Poster = m.Poster
		}
		if m.Rating > 0 {
			t.Rating = m.Rating
		}
		if len(m.Genres) > 0 {
			t.Genres = append([]string(nil), m.Genres...)
		}
		if len(m.Regions) > 0 {
			t.Regions = append([]string(nil), m.Regions...)
		}
		if m.OriginalTitle != "" {
			t.OriginalTitle = m.OriginalTitle
		}
		if t.Description == "" && m.Overview != "" {
			t.Description = m.Overview
		}
	}
	db.saveCoreLocked()
	db.saveUserLocked()
	db.mu.Unlock()
}

// AllTitlesWithMeta returns every title (including dynamic) for filter/enrich uses.
func (db *DB) AllTitles() []*Title {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]*Title, 0, len(db.data.Titles))
	for _, t := range db.data.Titles {
		cp := *t
		out = append(out, &cp)
	}
	return out
}

// ---------- subtitles ----------

func (db *DB) SubtitlesFor(titleID string) []*SubtitleRec {
	db.mu.RLock()
	defer db.mu.RUnlock()
	list := db.data.Subtitles[titleID]
	out := make([]*SubtitleRec, 0, len(list))
	for _, s := range list {
		cp := *s
		out = append(out, &cp)
	}
	return out
}

func (db *DB) AddSubtitle(s *SubtitleRec) {
	if s == nil {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Subtitles == nil {
		db.data.Subtitles = map[string][]*SubtitleRec{}
	}
	cp := *s
	if cp.AddedAt.IsZero() {
		cp.AddedAt = time.Now()
	}
	db.data.Subtitles[s.TitleID] = append(db.data.Subtitles[s.TitleID], &cp)
	db.saveUserLocked()
}

func (db *DB) RemoveSubtitle(titleID, id string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	list := db.data.Subtitles[titleID]
	out := make([]*SubtitleRec, 0, len(list))
	found := false
	for _, s := range list {
		if s.ID == id {
			found = true
			continue
		}
		out = append(out, s)
	}
	if found {
		db.data.Subtitles[titleID] = out
		db.saveUserLocked()
	}
	return found
}

// ---------- downloads ----------

func (db *DB) ListDownloads() []*DownloadTask {
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make([]*DownloadTask, 0, len(db.data.Downloads))
	for _, d := range db.data.Downloads {
		cp := *d
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (db *DB) GetDownload(id string) *DownloadTask {
	db.mu.RLock()
	defer db.mu.RUnlock()
	d := db.data.Downloads[id]
	if d == nil {
		return nil
	}
	cp := *d
	return &cp
}

func (db *DB) SaveDownload(d *DownloadTask) {
	if d == nil || d.ID == "" {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Downloads == nil {
		db.data.Downloads = map[string]*DownloadTask{}
	}
	cp := *d
	cp.UpdatedAt = time.Now()
	db.data.Downloads[d.ID] = &cp
	db.saveUserLocked()
}

func (db *DB) DeleteDownload(id string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	if _, ok := db.data.Downloads[id]; !ok {
		return false
	}
	delete(db.data.Downloads, id)
	db.saveUserLocked()
	return true
}

// ---------- danmaku cache ----------

func (db *DB) GetDanmakuCache(titleID string) *DanmakuCache {
	db.mu.RLock()
	defer db.mu.RUnlock()
	c := db.data.Danmaku[titleID]
	if c == nil {
		return nil
	}
	cp := *c
	cp.Items = append([]DanmakuItem(nil), c.Items...)
	return &cp
}

func (db *DB) SaveDanmakuCache(c *DanmakuCache) {
	if c == nil || c.TitleID == "" {
		return
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Danmaku == nil {
		db.data.Danmaku = map[string]*DanmakuCache{}
	}
	cp := *c
	db.data.Danmaku[c.TitleID] = &cp
	db.saveUserLocked()
}

func mediaPath(mediaDir, ref string) (string, bool) {
	rel := strings.TrimPrefix(ref, "local:")
	rel = strings.TrimLeft(rel, "/\\")
	abs := filepath.Join(mediaDir, filepath.FromSlash(rel))
	base := filepath.Clean(mediaDir) + string(os.PathSeparator)
	if !strings.HasPrefix(abs, base) {
		return "", false
	}
	return abs, true
}
