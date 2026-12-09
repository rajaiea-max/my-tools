package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type CookieOption struct {
	ID          string
	Name        string
	Description string
}

var CookieOptions = []CookieOption{
	{
		ID:          "none",
		Name:        "None (Disabled)",
		Description: "Do not send browser cookies to yt-dlp",
	},
	{
		ID:          "zen",
		Name:        "Zen Browser",
		Description: "Auto-detect Zen Browser profile (Firefox engine)",
	},
	{
		ID:          "firefox",
		Name:        "Firefox",
		Description: "Read cookies directly from Firefox",
	},
	{
		ID:          "chrome",
		Name:        "Google Chrome",
		Description: "Read cookies directly from Chrome",
	},
	{
		ID:          "edge",
		Name:        "Microsoft Edge",
		Description: "Read cookies directly from Edge",
	},
	{
		ID:          "brave",
		Name:        "Brave",
		Description: "Read cookies directly from Brave",
	},
	{
		ID:          "file",
		Name:        "Cookies File (cookies.txt)",
		Description: "Use an exported Netscape cookies.txt file",
	},
}

func GetCookieOptionIndex(id string) int {
	for i, opt := range CookieOptions {
		if opt.ID == id {
			return i
		}
	}
	return 0
}

// BuildCookieArgs returns the yt-dlp CLI arguments for the configured cookie source,
// a human-readable summary string, and any resolution error.
func BuildCookieArgs(cfg Config) ([]string, string, error) {
	source := strings.ToLower(strings.TrimSpace(cfg.CookieSource))
	customPath := strings.TrimSpace(cfg.CookiePath)

	switch source {
	case "", "none":
		return nil, "Disabled", nil

	case "file":
		if customPath == "" {
			return nil, "", fmt.Errorf("no cookies.txt file path configured")
		}
		if info, err := os.Stat(customPath); err != nil || info.IsDir() {
			return nil, "", fmt.Errorf("cookies file not found: %s", customPath)
		}
		return []string{"--cookies", customPath}, "File: " + customPath, nil

	case "zen":
		profileDir := customPath
		if profileDir == "" {
			var err error
			profileDir, err = FindZenProfileDir()
			if err != nil {
				return nil, "", err
			}
		} else {
			if info, err := os.Stat(profileDir); err != nil || !info.IsDir() {
				return nil, "", fmt.Errorf("Zen profile directory not found: %s", profileDir)
			}
		}
		return []string{"--cookies-from-browser", "firefox:" + profileDir}, "Zen (" + filepath.Base(profileDir) + ")", nil

	case "firefox", "chrome", "edge", "brave", "opera", "vivaldi", "chromium", "safari":
		spec := source
		desc := strings.ToUpper(source[:1]) + source[1:]
		if customPath != "" {
			spec = source + ":" + customPath
			desc = desc + " (" + filepath.Base(customPath) + ")"
		}
		return []string{"--cookies-from-browser", spec}, desc, nil

	default:
		spec := source
		if customPath != "" {
			spec = source + ":" + customPath
		}
		return []string{"--cookies-from-browser", spec}, spec, nil
	}
}

// FindZenProfileDir locates the active Zen Browser profile directory containing cookies.sqlite.
func FindZenProfileDir() (string, error) {
	return findZenProfileInRoots(zenBaseDirs())
}

func zenBaseDirs() []string {
	var roots []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			roots = append(roots, clean)
		}
	}

	switch runtime.GOOS {
	case "windows":
		if cfgDir, err := os.UserConfigDir(); err == nil {
			add(filepath.Join(cfgDir, "zen"))
			add(filepath.Join(cfgDir, "ZenBrowser"))
		}
		if appData := os.Getenv("APPDATA"); appData != "" {
			add(filepath.Join(appData, "zen"))
			add(filepath.Join(appData, "ZenBrowser"))
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			add(filepath.Join(home, "Library", "Application Support", "zen"))
			add(filepath.Join(home, "Library", "Application Support", "ZenBrowser"))
		}
	default:
		if home, err := os.UserHomeDir(); err == nil {
			add(filepath.Join(home, ".zen"))
		}
	}
	return roots
}

func findZenProfileInRoots(roots []string) (string, error) {
	for _, root := range roots {
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			continue
		}
		// 1. Try profiles.ini first for the default profile
		if p := parseProfilesIniDefault(root); p != "" {
			if hasCookiesDB(p) {
				return p, nil
			}
		}

		// 2. Scan Profiles/ (and root itself for Linux) for the most recently modified cookies.sqlite
		scanDirs := []string{filepath.Join(root, "Profiles"), root}
		var bestDir string
		var bestMod time.Time
		bestIsDefault := false

		for _, dir := range scanDirs {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				candidate := filepath.Join(dir, e.Name())
				cookieFile := filepath.Join(candidate, "cookies.sqlite")
				info, err := os.Stat(cookieFile)
				if err != nil || info.IsDir() {
					continue
				}
				isDef := strings.Contains(strings.ToLower(e.Name()), "default")
				if bestDir == "" ||
					(isDef && !bestIsDefault) ||
					(isDef == bestIsDefault && info.ModTime().After(bestMod)) {
					bestDir = candidate
					bestMod = info.ModTime()
					bestIsDefault = isDef
				}
			}
		}
		if bestDir != "" {
			return bestDir, nil
		}
	}
	return "", fmt.Errorf("Zen Browser profile not found (set custom profile path in Settings)")
}

func hasCookiesDB(profileDir string) bool {
	info, err := os.Stat(filepath.Join(profileDir, "cookies.sqlite"))
	return err == nil && !info.IsDir()
}

// parseProfilesIniDefault reads Mozilla-style profiles.ini and returns the default profile path if found.
func parseProfilesIniDefault(root string) string {
	f, err := os.Open(filepath.Join(root, "profiles.ini"))
	if err != nil {
		return ""
	}
	defer f.Close()

	var currentSection string
	var installDefault string
	var profilePath string
	var profileRelative = true
	var profileIsDefault bool
	var fallbackDefault string

	flushProfile := func() {
		if strings.HasPrefix(currentSection, "Profile") && profileIsDefault && profilePath != "" && fallbackDefault == "" {
			if profileRelative {
				fallbackDefault = filepath.Join(root, filepath.FromSlash(profilePath))
			} else {
				fallbackDefault = filepath.FromSlash(profilePath)
			}
		}
		profilePath = ""
		profileRelative = true
		profileIsDefault = false
	}

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flushProfile()
			currentSection = line[1 : len(line)-1]
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])

		if strings.HasPrefix(currentSection, "Install") && k == "Default" && v != "" && installDefault == "" {
			installDefault = filepath.Join(root, filepath.FromSlash(v))
		} else if strings.HasPrefix(currentSection, "Profile") {
			switch k {
			case "Path":
				profilePath = v
			case "IsRelative":
				profileRelative = (v == "1")
			case "Default":
				profileIsDefault = (v == "1")
			}
		}
	}
	flushProfile()

	if installDefault != "" {
		return installDefault
	}
	return fallbackDefault
}
