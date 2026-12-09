package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsYouTubeURL(t *testing.T) {
	valid := []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ",
		"https://youtube.com/shorts/abc123XYZ_-",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=RDAMVM",
		"https://www.youtube.com/playlist?list=PL1234567890",
	}
	for _, u := range valid {
		if !IsYouTubeURL(u) {
			t.Errorf("expected valid YouTube URL: %s", u)
		}
	}

	invalid := []string{
		"",
		"hello world",
		"https://google.com",
		"https://vimeo.com/12345",
	}
	for _, u := range invalid {
		if IsYouTubeURL(u) {
			t.Errorf("expected invalid YouTube URL: %s", u)
		}
	}
}

func TestProgressRegex(t *testing.T) {
	line := "[download]  45.2% of   52.30MiB at    4.12MiB/s ETA 00:07"
	m := progressRegex.FindStringSubmatch(line)
	if len(m) < 5 {
		t.Fatalf("expected match, got %v", m)
	}
	if m[1] != "45.2" || m[2] != "52.30MiB" || m[3] != "4.12MiB/s" || m[4] != "00:07" {
		t.Errorf("unexpected groups: %v", m[1:])
	}
}

func TestDownloadDirForPreset(t *testing.T) {
	cfg := Config{
		VideoDownloadDir: filepath.Join("C:", "Downloads", "video"),
		AudioDownloadDir: filepath.Join("C:", "Downloads", "audio"),
	}
	for _, p := range QualityPresets {
		got := cfg.DownloadDirForPreset(p)
		if p.IsAudio && got != cfg.AudioDownloadDir {
			t.Errorf("preset %s (audio): got %q, want %q", p.ID, got, cfg.AudioDownloadDir)
		}
		if !p.IsAudio && got != cfg.VideoDownloadDir {
			t.Errorf("preset %s (video): got %q, want %q", p.ID, got, cfg.VideoDownloadDir)
		}
	}
}

func TestQueuePersistence(t *testing.T) {
	tmp := t.TempDir()
	qPath := filepath.Join(tmp, "queue.json")
	cfg := Config{
		VideoDownloadDir: filepath.Join(tmp, "video"),
		AudioDownloadDir: filepath.Join(tmp, "audio"),
	}

	jobs := []*DownloadJob{
		{
			ID:        1,
			URL:       "https://www.youtube.com/watch?v=done1234567",
			Title:     "Finished Video",
			Quality:   GetPresetByID("1080p"),
			Status:    StatusCompleted,
			CreatedAt: time.Now(),
		},
		{
			ID:        2,
			URL:       "https://www.youtube.com/watch?v=dl123456789",
			Title:     "Currently Downloading",
			Quality:   GetPresetByID("720p"),
			Status:    StatusDownloading,
			Percent:   42.5,
			CreatedAt: time.Now(),
		},
		{
			ID:        3,
			URL:       "https://www.youtube.com/watch?v=aud12345678",
			Title:     "Pending Audio",
			Quality:   GetPresetByID("mp3"),
			Status:    StatusPending,
			CreatedAt: time.Now(),
		},
		{
			ID:        4,
			URL:       "https://www.youtube.com/watch?v=fail1234567",
			Title:     "Failed Video",
			Quality:   GetPresetByID("480p"),
			Status:    StatusFailed,
			ErrorMsg:  "Sign in to confirm",
			CreatedAt: time.Now(),
		},
	}

	if err := SaveQueueToFile(qPath, jobs); err != nil {
		t.Fatalf("SaveQueueToFile failed: %v", err)
	}

	restored := LoadQueueFromFile(qPath, cfg)
	if len(restored) != 3 {
		t.Fatalf("expected 3 unfinished jobs, got %d", len(restored))
	}
	if restored[0].URL != jobs[1].URL || restored[0].Status != StatusPending {
		t.Errorf("downloading job should restore as Ready: got url=%s status=%s", restored[0].URL, restored[0].Status)
	}
	if restored[1].Quality.ID != "mp3" || restored[1].SaveDir != cfg.AudioDownloadDir {
		t.Errorf("audio job should restore with mp3 and audio dir: got %s %s", restored[1].Quality.ID, restored[1].SaveDir)
	}
	if restored[2].Status != StatusFailed || restored[2].ErrorMsg != "Sign in to confirm" {
		t.Errorf("failed job should preserve status and error: got %s %q", restored[2].Status, restored[2].ErrorMsg)
	}
}

func TestFindZenProfileAndBuildCookieArgs(t *testing.T) {
	tmp := t.TempDir()
	zenRoot := filepath.Join(tmp, "zen")
	profDir := filepath.Join(zenRoot, "Profiles", "abc123.Default (release)")
	if err := os.MkdirAll(profDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profDir, "cookies.sqlite"), []byte("sqlite"), 0644); err != nil {
		t.Fatal(err)
	}
	profilesIni := "[Install1234]\nDefault=Profiles/abc123.Default (release)\n"
	if err := os.WriteFile(filepath.Join(zenRoot, "profiles.ini"), []byte(profilesIni), 0644); err != nil {
		t.Fatal(err)
	}

	found, err := findZenProfileInRoots([]string{zenRoot})
	if err != nil {
		t.Fatalf("expected Zen profile to be found, got err: %v", err)
	}
	if filepath.Clean(found) != filepath.Clean(profDir) {
		t.Errorf("got %q, want %q", found, profDir)
	}

	// BuildCookieArgs for zen with explicit path
	args, _, err := BuildCookieArgs(Config{CookieSource: "zen", CookiePath: profDir})
	if err != nil {
		t.Fatalf("BuildCookieArgs(zen) failed: %v", err)
	}
	if len(args) != 2 || args[0] != "--cookies-from-browser" || args[1] != "firefox:"+profDir {
		t.Errorf("unexpected zen cookie args: %v", args)
	}

	// BuildCookieArgs for none
	args, _, err = BuildCookieArgs(Config{CookieSource: "none"})
	if err != nil || len(args) != 0 {
		t.Errorf("expected no args for none, got %v err=%v", args, err)
	}

	// BuildCookieArgs for file
	cookieTxt := filepath.Join(tmp, "cookies.txt")
	if err := os.WriteFile(cookieTxt, []byte("# Netscape HTTP Cookie File\n"), 0644); err != nil {
		t.Fatal(err)
	}
	args, _, err = BuildCookieArgs(Config{CookieSource: "file", CookiePath: cookieTxt})
	if err != nil || len(args) != 2 || args[0] != "--cookies" || args[1] != cookieTxt {
		t.Errorf("unexpected file cookie args: %v err=%v", args, err)
	}
}

