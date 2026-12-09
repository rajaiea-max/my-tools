package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type QualityPreset struct {
	ID          string
	Name        string
	Description string
	FormatArgs  []string
	IsAudio     bool
}

var QualityPresets = []QualityPreset{
	{
		ID:          "best",
		Name:        "Best Available (Video + Audio)",
		Description: "Highest resolution MP4/MKV available",
		FormatArgs:  []string{"-f", "bv*+ba/b", "--merge-output-format", "mp4"},
	},
	{
		ID:          "1080p",
		Name:        "1080p Full HD (MP4)",
		Description: "Up to 1080p video with best audio",
		FormatArgs:  []string{"-f", "bv*[height<=1080]+ba/b[height<=1080]/bv*+ba/b", "--merge-output-format", "mp4"},
	},
	{
		ID:          "720p",
		Name:        "720p HD (MP4)",
		Description: "Up to 720p video with best audio",
		FormatArgs:  []string{"-f", "bv*[height<=720]+ba/b[height<=720]/bv*+ba/b", "--merge-output-format", "mp4"},
	},
	{
		ID:          "480p",
		Name:        "480p SD (MP4)",
		Description: "Up to 480p video with best audio",
		FormatArgs:  []string{"-f", "bv*[height<=480]+ba/b[height<=480]/bv*+ba/b", "--merge-output-format", "mp4"},
	},
	{
		ID:          "mp3",
		Name:        "Audio Only (MP3)",
		Description: "Extract audio and convert to MP3",
		FormatArgs:  []string{"-f", "ba/b", "-x", "--audio-format", "mp3", "--audio-quality", "0"},
		IsAudio:     true,
	},
	{
		ID:          "m4a",
		Name:        "Audio Only (M4A)",
		Description: "Extract best M4A audio stream",
		FormatArgs:  []string{"-f", "ba[ext=m4a]/ba/b", "-x", "--audio-format", "m4a"},
		IsAudio:     true,
	},
}

type Config struct {
	DefaultQuality   string `json:"default_quality"`
	VideoDownloadDir string `json:"video_download_dir"`
	AudioDownloadDir string `json:"audio_download_dir"`
	DownloadDir      string `json:"download_dir,omitempty"` // legacy fallback for migration
	AutoClipboard    bool   `json:"auto_clipboard"`
	YtDlpPath        string `json:"yt_dlp_path"`
	CookieSource     string `json:"cookie_source"`
	CookiePath       string `json:"cookie_path"`
}

func (c Config) DownloadDirForPreset(p QualityPreset) string {
	if p.IsAudio {
		if c.AudioDownloadDir != "" {
			return c.AudioDownloadDir
		}
		return defaultAudioDownloadDir()
	}
	if c.VideoDownloadDir != "" {
		return c.VideoDownloadDir
	}
	return defaultVideoDownloadDir()
}

func appConfigDir() string {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "."
	}
	appDir := filepath.Join(cfgDir, "yt-tui")
	_ = os.MkdirAll(appDir, 0755)
	return appDir
}

func configFilePath() string {
	dir := appConfigDir()
	if dir == "." {
		return "yt-tui-config.json"
	}
	return filepath.Join(dir, "config.json")
}

func defaultVideoDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		wd, _ := os.Getwd()
		return filepath.Join(wd, "video")
	}
	return filepath.Join(home, "Downloads", "video")
}

func defaultAudioDownloadDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		wd, _ := os.Getwd()
		return filepath.Join(wd, "audio")
	}
	return filepath.Join(home, "Downloads", "audio")
}

func defaultCookieSource() string {
	if _, err := FindZenProfileDir(); err == nil {
		return "zen"
	}
	return "none"
}

func LoadConfig() Config {
	cfg := Config{
		DefaultQuality:   "480p",
		VideoDownloadDir: defaultVideoDownloadDir(),
		AudioDownloadDir: defaultAudioDownloadDir(),
		AutoClipboard:    true,
		YtDlpPath:        "yt-dlp",
		CookieSource:     defaultCookieSource(),
	}

	data, err := os.ReadFile(configFilePath())
	if err != nil {
		return cfg
	}

	// Unmarshal into a fresh struct so empty fields can be migrated cleanly
	var loaded Config
	loaded.AutoClipboard = true
	if err := json.Unmarshal(data, &loaded); err != nil {
		return cfg
	}

	if loaded.DefaultQuality == "" {
		loaded.DefaultQuality = "480p"
	}
	if loaded.VideoDownloadDir == "" {
		if loaded.DownloadDir != "" {
			loaded.VideoDownloadDir = loaded.DownloadDir
		} else {
			loaded.VideoDownloadDir = defaultVideoDownloadDir()
		}
	}
	if loaded.AudioDownloadDir == "" {
		loaded.AudioDownloadDir = defaultAudioDownloadDir()
	}
	if loaded.YtDlpPath == "" {
		loaded.YtDlpPath = "yt-dlp"
	}
	if loaded.CookieSource == "" {
		loaded.CookieSource = defaultCookieSource()
	}
	return loaded
}

func SaveConfig(cfg Config) error {
	cfg.DownloadDir = "" // clear legacy field on save
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configFilePath(), data, 0644)
}

func GetPresetByID(id string) QualityPreset {
	for _, p := range QualityPresets {
		if p.ID == id {
			return p
		}
	}
	return QualityPresets[1] // fallback 1080p
}

