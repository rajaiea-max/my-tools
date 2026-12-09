package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type activeTab int

const (
	tabDownload activeTab = iota
	tabSettings
)

type downloadFocus int

const (
	focusURL downloadFocus = iota
	focusQuality
	focusQueue
)

type settingsFocus int

const (
	settingsFocusQuality settingsFocus = iota
	settingsFocusVideoDir
	settingsFocusAudioDir
	settingsFocusCookieSource
	settingsFocusCookiePath
	settingsFocusClipboard
	settingsFocusYtDlpPath
	settingsFocusCount
)

type clipboardTickMsg time.Time

func clipboardPollCmd() tea.Cmd {
	return tea.Tick(1500*time.Millisecond, func(t time.Time) tea.Msg {
		return clipboardTickMsg(t)
	})
}

type model struct {
	cfg             Config
	tab             activeTab
	dlFocus         downloadFocus
	setFocus        settingsFocus
	urlInput        textinput.Model
	videoDirInput   textinput.Model
	audioDirInput   textinput.Model
	cookiePathInput textinput.Model
	ytdlpInput      textinput.Model
	qualityCursor   int
	setQualCursor   int
	setCookieCursor int
	queueCursor     int
	jobs            []*DownloadJob
	nextJobID       int
	hub             *ProgressHub
	progBar         progress.Model

	lastClipURL   string
	clipBannerMsg string
	statusToast   string

	metaLoading bool
	metaURL     string
	metaTitle   string
	metaChannel string
	metaDur     string
	metaErr     string

	ytdlpChecking bool
	ytdlpReady    bool
	ytdlpVersion  string
	ytdlpErr      string

	width  int
	height int
}

func initialModel() model {
	cfg := LoadConfig()

	urlIn := textinput.New()
	urlIn.Placeholder = "https://www.youtube.com/watch?v=... (or copy a YouTube link)"
	urlIn.Focus()
	urlIn.CharLimit = 512
	urlIn.Width = 68

	videoDirIn := textinput.New()
	videoDirIn.Placeholder = "C:\\Users\\...\\Downloads\\video"
	videoDirIn.SetValue(cfg.VideoDownloadDir)
	videoDirIn.CharLimit = 512
	videoDirIn.Width = 60

	audioDirIn := textinput.New()
	audioDirIn.Placeholder = "C:\\Users\\...\\Downloads\\audio"
	audioDirIn.SetValue(cfg.AudioDownloadDir)
	audioDirIn.CharLimit = 512
	audioDirIn.Width = 60

	cookiePathIn := textinput.New()
	cookiePathIn.Placeholder = "Optional: custom profile folder or path to cookies.txt"
	cookiePathIn.SetValue(cfg.CookiePath)
	cookiePathIn.CharLimit = 512
	cookiePathIn.Width = 60

	ytdlpIn := textinput.New()
	ytdlpIn.Placeholder = "yt-dlp (or full path to yt-dlp.exe)"
	ytdlpIn.SetValue(cfg.YtDlpPath)
	ytdlpIn.CharLimit = 512
	ytdlpIn.Width = 60

	qIdx := 1
	for i, p := range QualityPresets {
		if p.ID == cfg.DefaultQuality {
			qIdx = i
			break
		}
	}

	cookieIdx := GetCookieOptionIndex(cfg.CookieSource)

	prog := progress.New(progress.WithDefaultGradient())
	prog.Width = 40

	_, hasLocal := CheckYtDlpInstalled(cfg.YtDlpPath)

	savedJobs := LoadQueue(cfg)
	nextID := 1
	for _, j := range savedJobs {
		if j.ID >= nextID {
			nextID = j.ID + 1
		}
	}

	m := model{
		cfg:             cfg,
		tab:             tabDownload,
		dlFocus:         focusURL,
		urlInput:        urlIn,
		videoDirInput:   videoDirIn,
		audioDirInput:   audioDirIn,
		cookiePathInput: cookiePathIn,
		ytdlpInput:      ytdlpIn,
		qualityCursor:   qIdx,
		setQualCursor:   qIdx,
		setCookieCursor: cookieIdx,
		jobs:            savedJobs,
		nextJobID:       nextID,
		hub:             NewProgressHub(),
		progBar:         prog,
		ytdlpChecking:   true,
		ytdlpReady:      hasLocal,
		width:           96,
		height:          30,
	}

	if len(savedJobs) > 0 {
		m.statusToast = fmt.Sprintf("Restored %d unfinished link(s) from previous session", len(savedJobs))
	}

	// Check clipboard on startup
	if cfg.AutoClipboard {
		if clipURL, ok := ReadClipboardYouTubeURL(); ok {
			m.lastClipURL = clipURL
			m.urlInput.SetValue(clipURL)
			m.clipBannerMsg = "Auto-added YouTube URL from clipboard to queue!"
			m.metaLoading = true
			m.metaURL = clipURL
			m.addPendingJob(clipURL)
		}
	}

	return m
}

func (m *model) saveQueue() {
	_ = SaveQueue(m.jobs)
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		textinput.Blink,
		m.hub.ListenCmd(),
		clipboardPollCmd(),
		EnsureAndUpdateYtDlpCmd(m.cfg.YtDlpPath, false),
	}
	if m.metaLoading && m.metaURL != "" && m.ytdlpReady {
		cmds = append(cmds, FetchMetadataCmd(m.cfg, m.metaURL))
	}
	return tea.Batch(cmds...)
}

func (m *model) addPendingJob(url string) *DownloadJob {
	url = strings.TrimSpace(url)
	if url == "" || !IsYouTubeURL(url) {
		return nil
	}
	// Avoid adding duplicate pending/active URL
	for _, j := range m.jobs {
		if j.URL == url && (j.Status == StatusPending || j.Status == StatusQueued || j.Status == StatusDownloading || j.Status == StatusFetching) {
			return j
		}
	}

	preset := QualityPresets[m.qualityCursor]
	title := url
	if m.metaURL == url && m.metaTitle != "" {
		title = m.metaTitle
	}

	job := &DownloadJob{
		ID:        m.nextJobID,
		URL:       url,
		Title:     title,
		Quality:   preset,
		SaveDir:   m.cfg.DownloadDirForPreset(preset),
		Status:    StatusPending,
		CreatedAt: time.Now(),
	}
	m.nextJobID++
	m.jobs = append([]*DownloadJob{job}, m.jobs...)
	m.queueCursor = 0
	m.saveQueue()
	return job
}

func (m *model) startJob(job *DownloadJob) {
	if job == nil {
		return
	}
	if job.Status == StatusDownloading || job.Status == StatusFetching || job.Status == StatusMerging {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job.CancelFunc = cancel
	job.Status = StatusQueued
	job.Percent = 0
	job.ErrorMsg = ""
	job.SaveDir = m.cfg.DownloadDirForPreset(job.Quality)
	m.saveQueue()
	StartDownloadWorker(ctx, m.hub, m.cfg, job)
}

func (m *model) startAllPendingJobs() int {
	count := 0
	for _, j := range m.jobs {
		if j.Status == StatusPending || j.Status == StatusFailed || j.Status == StatusCancelled {
			if j.Status == StatusPending {
				m.startJob(j)
				count++
			}
		}
	}
	return count
}

func (m *model) enqueueDownload(url string, startNow bool) tea.Cmd {
	url = strings.TrimSpace(url)
	if url == "" {
		m.statusToast = "Please enter or copy a YouTube URL first."
		return nil
	}
	if !IsYouTubeURL(url) {
		m.statusToast = "Invalid YouTube URL format."
		return nil
	}

	// Check if there is already a pending job for this URL
	for i, j := range m.jobs {
		if j.URL == url && j.Status == StatusPending {
			j.Quality = QualityPresets[m.qualityCursor]
			j.SaveDir = m.cfg.DownloadDirForPreset(j.Quality)
			m.queueCursor = i
			m.saveQueue()
			if startNow {
				m.startJob(j)
				m.statusToast = fmt.Sprintf("Started download #%d (%s)", j.ID, j.Quality.Name)
			} else {
				m.statusToast = fmt.Sprintf("Updated pending item #%d (%s)", j.ID, j.Quality.Name)
			}
			return nil
		}
	}

	job := m.addPendingJob(url)
	if job == nil {
		return nil
	}
	if startNow {
		m.startJob(job)
		m.statusToast = fmt.Sprintf("Started download #%d (%s)", job.ID, job.Quality.Name)
	} else {
		m.statusToast = fmt.Sprintf("Added #%d to queue (Ready to start)", job.ID)
	}
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		inputW := msg.Width - 22
		if inputW < 30 {
			inputW = 30
		}
		if inputW > 85 {
			inputW = 85
		}
		m.urlInput.Width = inputW
		m.videoDirInput.Width = inputW - 6
		m.audioDirInput.Width = inputW - 6
		m.cookiePathInput.Width = inputW - 6
		m.ytdlpInput.Width = inputW - 6
		return m, nil

	case clipboardTickMsg:
		if m.cfg.AutoClipboard {
			if clipURL, ok := ReadClipboardYouTubeURL(); ok && clipURL != m.lastClipURL {
				m.lastClipURL = clipURL
				m.urlInput.SetValue(clipURL)
				job := m.addPendingJob(clipURL)
				if job != nil {
					m.clipBannerMsg = fmt.Sprintf("Auto-added #%d from clipboard (Ready to start)", job.ID)
					m.statusToast = fmt.Sprintf("Added clipboard link to queue as #%d — press Enter or 'a' to start!", job.ID)
				} else {
					m.clipBannerMsg = "Detected YouTube link in clipboard!"
				}
				m.metaLoading = true
				m.metaURL = clipURL
				m.metaTitle = ""
				m.metaChannel = ""
				m.metaDur = ""
				m.metaErr = ""
				cmds = append(cmds, FetchMetadataCmd(m.cfg, clipURL))
			}
		}
		cmds = append(cmds, clipboardPollCmd())
		return m, tea.Batch(cmds...)

	case YtDlpStatusMsg:
		m.ytdlpChecking = false
		if msg.Err != nil {
			m.ytdlpReady = false
			m.ytdlpErr = msg.Err.Error()
			m.statusToast = "yt-dlp auto-download failed: " + msg.Err.Error()
			return m, nil
		}
		m.ytdlpReady = msg.Ready
		m.ytdlpVersion = msg.Version
		m.ytdlpErr = ""
		if msg.BinPath != "" && (m.cfg.YtDlpPath == "" || m.cfg.YtDlpPath == "yt-dlp") {
			m.cfg.YtDlpPath = msg.BinPath
			m.ytdlpInput.SetValue(msg.BinPath)
			_ = SaveConfig(m.cfg)
		}
		if msg.Message != "" {
			m.statusToast = msg.Message
		}
		// Fetch metadata for any pending jobs that don't have a title yet
		var fetchCmds []tea.Cmd
		if m.metaURL != "" && m.metaTitle == "" {
			m.metaLoading = true
			m.metaErr = ""
			fetchCmds = append(fetchCmds, FetchMetadataCmd(m.cfg, m.metaURL))
		}
		for _, j := range m.jobs {
			if j.Title == j.URL && j.URL != m.metaURL {
				fetchCmds = append(fetchCmds, FetchMetadataCmd(m.cfg, j.URL))
			}
		}
		return m, tea.Batch(fetchCmds...)

	case VideoMetadataMsg:
		if msg.Err == nil && msg.Title != "" {
			updated := false
			for _, j := range m.jobs {
				if j.URL == msg.URL {
					j.Title = msg.Title
					j.Duration = msg.Duration
					j.Channel = msg.Channel
					updated = true
				}
			}
			if updated {
				m.saveQueue()
			}
		}
		if msg.URL == m.metaURL {
			m.metaLoading = false
			if msg.Err != nil {
				m.metaErr = msg.Err.Error()
			} else {
				m.metaTitle = msg.Title
				m.metaDur = msg.Duration
				m.metaChannel = msg.Channel
			}
		}
		return m, nil

	case JobProgressMsg:
		shouldSave := false
		for _, j := range m.jobs {
			if j.ID == msg.JobID {
				prevStatus := j.Status
				prevTitle := j.Title
				if msg.Title != "" {
					j.Title = msg.Title
				}
				if msg.Status != "" {
					j.Status = msg.Status
				}
				if msg.Percent > 0 {
					j.Percent = msg.Percent
				}
				if msg.Speed != "" {
					j.Speed = msg.Speed
				}
				if msg.ETA != "" {
					j.ETA = msg.ETA
				}
				if msg.Size != "" {
					j.Size = msg.Size
				}
				if msg.OutputFile != "" {
					j.OutputFile = msg.OutputFile
				}
				if msg.ErrorMsg != "" {
					j.ErrorMsg = msg.ErrorMsg
				}
				if j.Status != prevStatus || j.Title != prevTitle {
					shouldSave = true
				}
				break
			}
		}
		if shouldSave {
			m.saveQueue()
		}
		cmds = append(cmds, m.hub.ListenCmd())
		return m, tea.Batch(cmds...)

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			m.saveQueue()
			for _, j := range m.jobs {
				if j.CancelFunc != nil {
					j.CancelFunc()
				}
			}
			return m, tea.Quit

		case "q":
			// Only quit with 'q' if not typing inside a focused text input
			if !m.isTyping() {
				m.saveQueue()
				for _, j := range m.jobs {
					if j.CancelFunc != nil {
						j.CancelFunc()
					}
				}
				return m, tea.Quit
			}

		case "f1":
			m.switchTab(tabDownload)
			return m, nil

		case "f2", "ctrl+s":
			if m.tab == tabDownload {
				m.switchTab(tabSettings)
			} else {
				m.saveSettings()
				m.switchTab(tabDownload)
			}
			return m, nil

		case "ctrl+v", "alt+p":
			raw := ReadClipboardRaw()
			if raw != "" {
				if m.tab == tabDownload {
					m.urlInput.SetValue(raw)
					m.clipBannerMsg = "Pasted from clipboard"
					if IsYouTubeURL(raw) {
						m.lastClipURL = raw
						m.addPendingJob(raw)
						m.metaLoading = true
						m.metaURL = raw
						m.metaTitle = ""
						m.metaErr = ""
						cmds = append(cmds, FetchMetadataCmd(m.cfg, raw))
					}
				} else if m.tab == tabSettings {
					switch m.setFocus {
					case settingsFocusVideoDir:
						m.videoDirInput.SetValue(raw)
					case settingsFocusAudioDir:
						m.audioDirInput.SetValue(raw)
					case settingsFocusCookiePath:
						m.cookiePathInput.SetValue(raw)
					case settingsFocusYtDlpPath:
						m.ytdlpInput.SetValue(raw)
					}
				}
			}
			return m, tea.Batch(cmds...)

		case "ctrl+u":
			if !m.ytdlpChecking {
				m.ytdlpChecking = true
				m.statusToast = "Checking for yt-dlp updates..."
				return m, EnsureAndUpdateYtDlpCmd(m.cfg.YtDlpPath, true)
			}
			return m, nil

		case "ctrl+f":
			if m.tab == tabDownload {
				u := strings.TrimSpace(m.urlInput.Value())
				if IsYouTubeURL(u) {
					m.metaLoading = true
					m.metaURL = u
					m.metaTitle = ""
					m.metaErr = ""
					m.statusToast = "Fetching video metadata..."
					return m, FetchMetadataCmd(m.cfg, u)
				}
				m.statusToast = "Enter a valid YouTube URL to fetch info."
				return m, nil
			}
		}

		if m.tab == tabDownload {
			return m.updateDownloadTab(msg)
		}
		return m.updateSettingsTab(msg)
	}

	return m, tea.Batch(cmds...)
}

func (m model) isTyping() bool {
	if m.tab == tabDownload && m.dlFocus == focusURL {
		return true
	}
	if m.tab == tabSettings && (m.setFocus == settingsFocusVideoDir ||
		m.setFocus == settingsFocusAudioDir ||
		m.setFocus == settingsFocusCookiePath ||
		m.setFocus == settingsFocusYtDlpPath) {
		return true
	}
	return false
}

func (m *model) blurAllInputs() {
	m.urlInput.Blur()
	m.videoDirInput.Blur()
	m.audioDirInput.Blur()
	m.cookiePathInput.Blur()
	m.ytdlpInput.Blur()
}

func (m *model) focusSettingsInput() {
	m.blurAllInputs()
	switch m.setFocus {
	case settingsFocusVideoDir:
		m.videoDirInput.Focus()
	case settingsFocusAudioDir:
		m.audioDirInput.Focus()
	case settingsFocusCookiePath:
		m.cookiePathInput.Focus()
	case settingsFocusYtDlpPath:
		m.ytdlpInput.Focus()
	}
}

func (m *model) switchTab(t activeTab) {
	m.tab = t
	m.blurAllInputs()
	if t == tabDownload {
		if m.dlFocus == focusURL {
			m.urlInput.Focus()
		}
	} else {
		m.focusSettingsInput()
	}
}

func (m *model) saveSettings() {
	m.cfg.DefaultQuality = QualityPresets[m.setQualCursor].ID
	if vDir := strings.TrimSpace(m.videoDirInput.Value()); vDir != "" {
		m.cfg.VideoDownloadDir = vDir
	}
	if aDir := strings.TrimSpace(m.audioDirInput.Value()); aDir != "" {
		m.cfg.AudioDownloadDir = aDir
	}
	m.cfg.CookieSource = CookieOptions[m.setCookieCursor].ID
	m.cfg.CookiePath = strings.TrimSpace(m.cookiePathInput.Value())
	if ytPath := strings.TrimSpace(m.ytdlpInput.Value()); ytPath != "" {
		m.cfg.YtDlpPath = ytPath
	}
	_ = SaveConfig(m.cfg)
	m.qualityCursor = m.setQualCursor

	// Update SaveDir for any pending/ready jobs to reflect the new folder settings
	for _, j := range m.jobs {
		if j.Status == StatusPending || j.Status == StatusFailed || j.Status == StatusCancelled {
			j.SaveDir = m.cfg.DownloadDirForPreset(j.Quality)
		}
	}
	m.saveQueue()
	m.statusToast = "Settings saved as default!"
}

func (m model) updateDownloadTab(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "tab", "shift+tab":
		if msg.String() == "tab" {
			m.dlFocus = (m.dlFocus + 1) % 3
		} else {
			m.dlFocus = (m.dlFocus + 2) % 3
		}
		if m.dlFocus == focusURL {
			m.urlInput.Focus()
		} else {
			m.urlInput.Blur()
		}
		return m, nil

	case "enter", "s":
		if msg.String() == "s" && m.dlFocus == focusURL {
			break // let 's' be typed into URL input
		}
		if m.dlFocus == focusQueue {
			if len(m.jobs) > 0 && m.queueCursor < len(m.jobs) {
				job := m.jobs[m.queueCursor]
				if job.Status == StatusPending || job.Status == StatusFailed || job.Status == StatusCancelled {
					m.startJob(job)
					m.statusToast = fmt.Sprintf("Started download #%d (%s)", job.ID, job.Quality.Name)
				} else {
					m.statusToast = fmt.Sprintf("Job #%d is already %s", job.ID, job.Status)
				}
			}
			return m, nil
		}
		if msg.String() == "enter" && (m.dlFocus == focusURL || m.dlFocus == focusQuality) {
			cmd := m.enqueueDownload(m.urlInput.Value(), true)
			return m, cmd
		}
		return m, nil

	case "a", "ctrl+a":
		if msg.String() == "a" && m.dlFocus == focusURL {
			break // let 'a' be typed into URL input
		}
		started := m.startAllPendingJobs()
		if started > 0 {
			m.statusToast = fmt.Sprintf("Started %d pending download(s)!", started)
		} else {
			m.statusToast = "No pending downloads waiting in queue."
		}
		return m, nil

	case "up", "k":
		if m.dlFocus == focusQuality {
			if m.qualityCursor > 0 {
				m.qualityCursor--
			}
			return m, nil
		} else if m.dlFocus == focusQueue {
			if m.queueCursor > 0 {
				m.queueCursor--
			}
			return m, nil
		}

	case "down", "j":
		if m.dlFocus == focusQuality {
			if m.qualityCursor < len(QualityPresets)-1 {
				m.qualityCursor++
			}
			return m, nil
		} else if m.dlFocus == focusQueue {
			if m.queueCursor < len(m.jobs)-1 {
				m.queueCursor++
			}
			return m, nil
		}

	case "left", "h", "right", "l":
		if m.dlFocus == focusQueue && len(m.jobs) > 0 && m.queueCursor < len(m.jobs) {
			job := m.jobs[m.queueCursor]
			if job.Status == StatusPending || job.Status == StatusFailed || job.Status == StatusCancelled {
				curIdx := 0
				for i, p := range QualityPresets {
					if p.ID == job.Quality.ID {
						curIdx = i
						break
					}
				}
				if msg.String() == "left" || msg.String() == "h" {
					curIdx = (curIdx + len(QualityPresets) - 1) % len(QualityPresets)
				} else {
					curIdx = (curIdx + 1) % len(QualityPresets)
				}
				job.Quality = QualityPresets[curIdx]
				job.SaveDir = m.cfg.DownloadDirForPreset(job.Quality)
				m.saveQueue()
				m.statusToast = fmt.Sprintf("Changed #%d quality to %s", job.ID, job.Quality.Name)
			}
			return m, nil
		}

	case "x", "delete":
		if m.dlFocus == focusQueue && len(m.jobs) > 0 && m.queueCursor < len(m.jobs) {
			job := m.jobs[m.queueCursor]
			if job.Status == StatusDownloading || job.Status == StatusQueued || job.Status == StatusFetching {
				if job.CancelFunc != nil {
					job.CancelFunc()
				}
				job.Status = StatusCancelled
				m.saveQueue()
				m.statusToast = fmt.Sprintf("Cancelled job #%d", job.ID)
			} else {
				// Remove from list
				m.jobs = append(m.jobs[:m.queueCursor], m.jobs[m.queueCursor+1:]...)
				if m.queueCursor >= len(m.jobs) && m.queueCursor > 0 {
					m.queueCursor--
				}
				m.saveQueue()
				m.statusToast = "Removed job from list"
			}
			return m, nil
		}

	case "p":
		if m.dlFocus != focusURL {
			if clipURL, ok := ReadClipboardYouTubeURL(); ok {
				m.urlInput.SetValue(clipURL)
				m.lastClipURL = clipURL
				m.addPendingJob(clipURL)
				m.clipBannerMsg = "Pasted & queued YouTube URL from clipboard!"
				m.metaLoading = true
				m.metaURL = clipURL
				m.metaTitle = ""
				m.metaErr = ""
				return m, FetchMetadataCmd(m.cfg, clipURL)
			}
			m.statusToast = "No valid YouTube URL found in clipboard."
			return m, nil
		}
	}

	if m.dlFocus == focusURL {
		prevVal := m.urlInput.Value()
		var cmd tea.Cmd
		m.urlInput, cmd = m.urlInput.Update(msg)
		newVal := strings.TrimSpace(m.urlInput.Value())
		if newVal != strings.TrimSpace(prevVal) && IsYouTubeURL(newVal) && newVal != m.metaURL {
			m.metaLoading = true
			m.metaURL = newVal
			m.metaTitle = ""
			m.metaErr = ""
			return m, tea.Batch(cmd, FetchMetadataCmd(m.cfg, newVal))
		}
		return m, cmd
	}

	return m, nil
}

func (m model) updateSettingsTab(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "tab", "shift+tab":
		if msg.String() == "tab" {
			m.setFocus = (m.setFocus + 1) % settingsFocusCount
		} else {
			m.setFocus = (m.setFocus + settingsFocusCount - 1) % settingsFocusCount
		}
		m.focusSettingsInput()
		return m, nil

	case "up", "k":
		if m.setFocus == settingsFocusQuality {
			if m.setQualCursor > 0 {
				m.setQualCursor--
			}
			return m, nil
		}
		if m.setFocus == settingsFocusCookieSource {
			m.setCookieCursor = (m.setCookieCursor + len(CookieOptions) - 1) % len(CookieOptions)
			return m, nil
		}

	case "down", "j":
		if m.setFocus == settingsFocusQuality {
			if m.setQualCursor < len(QualityPresets)-1 {
				m.setQualCursor++
			}
			return m, nil
		}
		if m.setFocus == settingsFocusCookieSource {
			m.setCookieCursor = (m.setCookieCursor + 1) % len(CookieOptions)
			return m, nil
		}

	case "left", "h":
		if m.setFocus == settingsFocusCookieSource {
			m.setCookieCursor = (m.setCookieCursor + len(CookieOptions) - 1) % len(CookieOptions)
			return m, nil
		}

	case "right", "l":
		if m.setFocus == settingsFocusCookieSource {
			m.setCookieCursor = (m.setCookieCursor + 1) % len(CookieOptions)
			return m, nil
		}

	case " ", "enter":
		if m.setFocus == settingsFocusClipboard && msg.String() == " " {
			m.cfg.AutoClipboard = !m.cfg.AutoClipboard
			return m, nil
		}
		if m.setFocus == settingsFocusCookieSource && msg.String() == " " {
			m.setCookieCursor = (m.setCookieCursor + 1) % len(CookieOptions)
			return m, nil
		}
		if msg.String() == "enter" {
			m.saveSettings()
			m.switchTab(tabDownload)
			return m, nil
		}
	}

	switch m.setFocus {
	case settingsFocusVideoDir:
		var cmd tea.Cmd
		m.videoDirInput, cmd = m.videoDirInput.Update(msg)
		return m, cmd
	case settingsFocusAudioDir:
		var cmd tea.Cmd
		m.audioDirInput, cmd = m.audioDirInput.Update(msg)
		return m, cmd
	case settingsFocusCookiePath:
		var cmd tea.Cmd
		m.cookiePathInput, cmd = m.cookiePathInput.Update(msg)
		return m, cmd
	case settingsFocusYtDlpPath:
		var cmd tea.Cmd
		m.ytdlpInput, cmd = m.ytdlpInput.Update(msg)
		return m, cmd
	}

	return m, nil
}

// Styles
var (
	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#E11D48")).
			Padding(0, 2)

	activeTabStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F43F5E")).
			Border(lipgloss.NormalBorder(), false, false, true, false).
			BorderForeground(lipgloss.Color("#F43F5E")).
			Padding(0, 2)

	inactiveTabStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#94A3B8")).
				Padding(0, 2)

	panelStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#475569")).
			Padding(0, 1)

	focusedPanelStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("#38BDF8")).
				Padding(0, 1)

	labelStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#38BDF8"))

	subtleStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#94A3B8"))

	successStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#10B981"))

	warnStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F59E0B"))

	errStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#EF4444"))
)

func (m model) View() string {
	var b strings.Builder

	// Top Header & Tabs
	header := titleStyle.Render(" ▶ YT-TUI Downloader ")
	tab1 := inactiveTabStyle.Render("[F1] Download & Queue")
	tab2 := inactiveTabStyle.Render("[F2] Default Quality & Location")
	if m.tab == tabDownload {
		tab1 = activeTabStyle.Render("[F1] Download & Queue")
	} else {
		tab2 = activeTabStyle.Render("[F2] Default Quality & Location")
	}

	_, ytdlpOK := CheckYtDlpInstalled(m.cfg.YtDlpPath)
	var ytdlpBadge string
	if m.ytdlpChecking {
		if ytdlpOK {
			ytdlpBadge = warnStyle.Render("⟳ Updating yt-dlp...")
		} else {
			ytdlpBadge = warnStyle.Render("⟳ Auto-downloading yt-dlp...")
		}
	} else if ytdlpOK || m.ytdlpReady {
		verText := "● yt-dlp ready"
		if m.ytdlpVersion != "" {
			verText = fmt.Sprintf("● yt-dlp %s", m.ytdlpVersion)
		}
		ytdlpBadge = successStyle.Render(verText)
	} else {
		ytdlpBadge = errStyle.Render("✖ yt-dlp missing (Ctrl+U to retry download)")
	}

	b.WriteString(lipgloss.JoinHorizontal(lipgloss.Center, header, "  ", tab1, " ", tab2, "   ", ytdlpBadge))
	b.WriteString("\n\n")

	panelW := m.width - 4
	if panelW < 60 {
		panelW = 60
	}

	if m.tab == tabDownload {
		b.WriteString(m. renderDownloadView(panelW))
	} else {
		b.WriteString(m.renderSettingsView(panelW))
	}

	// Footer Status & Shortcuts
	b.WriteString("\n")
	if m.statusToast != "" {
		b.WriteString("  " + warnStyle.Render("ℹ "+m.statusToast) + "\n")
	}
	help := subtleStyle.Render("  [Tab] Focus  [Enter/s] Start Selected  [Ctrl+A/a] Start All Ready  [←/→] Change Quality in Queue  [x] Cancel/Remove  [F2] Settings  [q] Quit")
	b.WriteString(help)

	return b.String()
}

func (m model) renderDownloadView(panelW int) string {
	var out strings.Builder

	// 1. URL Box
	urlBoxStyle := panelStyle.Copy().Width(panelW)
	if m.dlFocus == focusURL {
		urlBoxStyle = focusedPanelStyle.Copy().Width(panelW)
	}

	var urlContent strings.Builder
	clipStatus := subtleStyle.Render("Auto-Clipboard: OFF")
	if m.cfg.AutoClipboard {
		clipStatus = successStyle.Render("Auto-Clipboard: ON")
	}
	var cookieBadge string
	if args, desc, err := BuildCookieArgs(m.cfg); err != nil {
		cookieBadge = errStyle.Render("Cookies: ✖ " + err.Error())
	} else if len(args) > 0 {
		cookieBadge = successStyle.Render("Cookies: " + desc)
	} else {
		cookieBadge = subtleStyle.Render("Cookies: OFF")
	}
	urlContent.WriteString(fmt.Sprintf("%s    %s    %s\n", labelStyle.Render("1. YouTube Video URL"), clipStatus, cookieBadge))
	urlContent.WriteString(m.urlInput.View() + "\n")

	if m.clipBannerMsg != "" {
		urlContent.WriteString(successStyle.Render("✓ "+m.clipBannerMsg) + "  ")
	}
	if m.metaLoading {
		urlContent.WriteString(warnStyle.Render("⟳ Fetching video metadata..."))
	} else if m.metaTitle != "" {
		info := fmt.Sprintf("🎬 %s", m.metaTitle)
		if m.metaChannel != "" {
			info += fmt.Sprintf("  •  👤 %s", m.metaChannel)
		}
		if m.metaDur != "" {
			info += fmt.Sprintf("  •  ⏱ %s", m.metaDur)
		}
		urlContent.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#E2E8F0")).Bold(true).Render(info))
	} else if m.metaErr != "" {
		urlContent.WriteString(errStyle.Render("⚠ Metadata preview unavailable: " + m.metaErr))
	}

	out.WriteString(urlBoxStyle.Render(urlContent.String()) + "\n")

	// 2. Quality & Destination Box
	qualBoxStyle := panelStyle.Copy().Width(panelW)
	if m.dlFocus == focusQuality {
		qualBoxStyle = focusedPanelStyle.Copy().Width(panelW)
	}

	var qualContent strings.Builder
	activePreset := QualityPresets[m.qualityCursor]
	destKind := "Video"
	if activePreset.IsAudio {
		destKind = "Audio"
	}
	qualContent.WriteString(fmt.Sprintf("%s   %s\n",
		labelStyle.Render("2. Quality Preset (↑/↓ to change, Enter to Download)"),
		subtleStyle.Render(fmt.Sprintf("Save %s to: %s", destKind, m.cfg.DownloadDirForPreset(activePreset))),
	))

	for i, p := range QualityPresets {
		cursor := "  "
		nameStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#CBD5E1"))
		if i == m.qualityCursor {
			cursor = "▸ "
			nameStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8"))
		}
		defaultTag := ""
		if p.ID == m.cfg.DefaultQuality {
			defaultTag = subtleStyle.Render(" [Default]")
		}
		qualContent.WriteString(fmt.Sprintf("%s%-34s %s%s\n",
			cursor,
			nameStyle.Render(p.Name),
			subtleStyle.Render("- "+p.Description),
			defaultTag,
		))
	}
	out.WriteString(qualBoxStyle.Render(strings.TrimSuffix(qualContent.String(), "\n")) + "\n")

	// 3. Downloads Queue Box
	queueBoxStyle := panelStyle.Copy().Width(panelW)
	if m.dlFocus == focusQueue {
		queueBoxStyle = focusedPanelStyle.Copy().Width(panelW)
	}

	var qContent strings.Builder
	qContent.WriteString(fmt.Sprintf("%s %s\n",
		labelStyle.Render(fmt.Sprintf("3. Downloads Queue (%d)", len(m.jobs))),
		subtleStyle.Render("(Enter/'s': Start item • 'a'/Ctrl+A: Start all • ←/→: Change quality • 'x': Cancel/Remove)"),
	))

	if len(m.jobs) == 0 {
		qContent.WriteString(subtleStyle.Render("  No links in queue yet. Copy any YouTube link and it will appear here automatically!"))
	} else {
		maxVisible := 6
		for i, job := range m.jobs {
			if i >= maxVisible {
				qContent.WriteString(subtleStyle.Render(fmt.Sprintf("  ... and %d more downloads", len(m.jobs)-maxVisible)))
				break
			}
			sel := "  "
			if m.dlFocus == focusQueue && i == m.queueCursor {
				sel = "▸ "
			}

			statusBadge := m.formatStatusBadge(job.Status)
			title := job.Title
			if len(title) > 48 {
				title = title[:45] + "..."
			}

			qContent.WriteString(fmt.Sprintf("%s#%d [%s] %s  %s\n",
				sel, job.ID, job.Quality.ID, title, statusBadge))

			if job.Status == StatusDownloading || job.Status == StatusMerging {
				bar := m.progBar.ViewAs(job.Percent / 100.0)
				stats := fmt.Sprintf(" %.1f%%", job.Percent)
				if job.Size != "" {
					stats += fmt.Sprintf(" of %s", job.Size)
				}
				if job.Speed != "" {
					stats += fmt.Sprintf(" • %s", job.Speed)
				}
				if job.ETA != "" {
					stats += fmt.Sprintf(" • ETA %s", job.ETA)
				}
				qContent.WriteString(fmt.Sprintf("     %s%s\n", bar, subtleStyle.Render(stats)))
			} else if job.Status == StatusCompleted && job.OutputFile != "" {
				qContent.WriteString("     " + subtleStyle.Render("Saved: "+job.OutputFile) + "\n")
			} else if job.Status == StatusFailed && job.ErrorMsg != "" {
				qContent.WriteString("     " + errStyle.Render("Error: "+job.ErrorMsg) + "\n")
			}
		}
	}

	out.WriteString(queueBoxStyle.Render(strings.TrimSuffix(qContent.String(), "\n")))
	return out.String()
}

func (m model) renderSettingsView(panelW int) string {
	var out strings.Builder

	// 1. Default Quality (compact 2-column grid)
	qBox := panelStyle.Copy().Width(panelW)
	if m.setFocus == settingsFocusQuality {
		qBox = focusedPanelStyle.Copy().Width(panelW)
	}
	var qc strings.Builder
	qc.WriteString(labelStyle.Render("1. Default Video/Audio Quality (↑/↓ to select)") + "\n")
	half := (len(QualityPresets) + 1) / 2
	for row := 0; row < half; row++ {
		leftIdx := row
		rightIdx := row + half
		renderItem := func(idx int) string {
			p := QualityPresets[idx]
			radio := "( )"
			st := lipgloss.NewStyle().Foreground(lipgloss.Color("#CBD5E1"))
			if idx == m.setQualCursor {
				radio = "(•)"
				st = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8"))
			}
			return fmt.Sprintf("  %s %-32s", radio, st.Render(p.Name))
		}
		line := renderItem(leftIdx)
		if rightIdx < len(QualityPresets) {
			line += "  " + renderItem(rightIdx)
		}
		qc.WriteString(line + "\n")
	}
	out.WriteString(qBox.Render(strings.TrimSuffix(qc.String(), "\n")) + "\n")

	// 2. Video Download Directory
	vDirBox := panelStyle.Copy().Width(panelW)
	if m.setFocus == settingsFocusVideoDir {
		vDirBox = focusedPanelStyle.Copy().Width(panelW)
	}
	var vdc strings.Builder
	vdc.WriteString(labelStyle.Render("2. Video Download Folder") + "  ")
	vDirVal := strings.TrimSpace(m.videoDirInput.Value())
	if info, err := os.Stat(vDirVal); err == nil && info.IsDir() {
		vdc.WriteString(successStyle.Render("✓ Exists"))
	} else {
		vdc.WriteString(warnStyle.Render("ℹ Will be created automatically"))
	}
	vdc.WriteString("\n" + m.videoDirInput.View())
	out.WriteString(vDirBox.Render(vdc.String()) + "\n")

	// 3. Audio Download Directory
	aDirBox := panelStyle.Copy().Width(panelW)
	if m.setFocus == settingsFocusAudioDir {
		aDirBox = focusedPanelStyle.Copy().Width(panelW)
	}
	var adc strings.Builder
	adc.WriteString(labelStyle.Render("3. Audio Download Folder (MP3 / M4A)") + "  ")
	aDirVal := strings.TrimSpace(m.audioDirInput.Value())
	if info, err := os.Stat(aDirVal); err == nil && info.IsDir() {
		adc.WriteString(successStyle.Render("✓ Exists"))
	} else {
		adc.WriteString(warnStyle.Render("ℹ Will be created automatically"))
	}
	adc.WriteString("\n" + m.audioDirInput.View())
	out.WriteString(aDirBox.Render(adc.String()) + "\n")

	// 4. Browser Cookies Source
	cSrcBox := panelStyle.Copy().Width(panelW)
	if m.setFocus == settingsFocusCookieSource {
		cSrcBox = focusedPanelStyle.Copy().Width(panelW)
	}
	var csc strings.Builder
	csc.WriteString(labelStyle.Render("4. Authentication Cookies (←/→ or ↑/↓ to switch)") + "\n")
	var optBadges []string
	for i, opt := range CookieOptions {
		if i == m.setCookieCursor {
			optBadges = append(optBadges, lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#0F172A")).Background(lipgloss.Color("#38BDF8")).Padding(0, 1).Render(opt.Name))
		} else {
			optBadges = append(optBadges, subtleStyle.Render(" "+opt.Name+" "))
		}
	}
	csc.WriteString("  " + strings.Join(optBadges, " ") + "\n")
	previewCfg := m.cfg
	previewCfg.CookieSource = CookieOptions[m.setCookieCursor].ID
	previewCfg.CookiePath = strings.TrimSpace(m.cookiePathInput.Value())
	if args, desc, err := BuildCookieArgs(previewCfg); err != nil {
		csc.WriteString("  " + errStyle.Render("✖ "+err.Error()))
	} else if len(args) > 0 {
		csc.WriteString("  " + successStyle.Render("✓ Active: "+desc) + subtleStyle.Render("  (If locked while browser is open, close browser or use cookies.txt)"))
	} else {
		csc.WriteString("  " + subtleStyle.Render("No cookies will be sent. Choose Zen Browser or another browser to bypass YouTube bot checks."))
	}
	out.WriteString(cSrcBox.Render(csc.String()) + "\n")

	// 5. Custom Cookie / Profile Path
	cPathBox := panelStyle.Copy().Width(panelW)
	if m.setFocus == settingsFocusCookiePath {
		cPathBox = focusedPanelStyle.Copy().Width(panelW)
	}
	var cpc strings.Builder
	pathLabel := "5. Custom Cookie / Browser Profile Path (Optional — leave blank for auto-detect)"
	if CookieOptions[m.setCookieCursor].ID == "file" {
		pathLabel = "5. Path to cookies.txt File (Required for File mode)"
	}
	cpc.WriteString(labelStyle.Render(pathLabel) + "\n")
	cpc.WriteString(m.cookiePathInput.View())
	out.WriteString(cPathBox.Render(cpc.String()) + "\n")

	// 6. Clipboard Auto-Detection Toggle
	clipBox := panelStyle.Copy().Width(panelW)
	if m.setFocus == settingsFocusClipboard {
		clipBox = focusedPanelStyle.Copy().Width(panelW)
	}
	chk := "[ ]"
	if m.cfg.AutoClipboard {
		chk = "[✓]"
	}
	clipStr := fmt.Sprintf("%s  %s Automatically read clipboard for YouTube URLs (Space to toggle)",
		labelStyle.Render("6. Clipboard Monitoring:"),
		successStyle.Render(chk),
	)
	out.WriteString(clipBox.Render(clipStr) + "\n")

	// 7. yt-dlp Executable Path
	ytBox := panelStyle.Copy().Width(panelW)
	if m.setFocus == settingsFocusYtDlpPath {
		ytBox = focusedPanelStyle.Copy().Width(panelW)
	}
	var yc strings.Builder
	yc.WriteString(labelStyle.Render("7. yt-dlp Executable Path (Ctrl+U to update)") + "  ")
	if m.ytdlpChecking {
		yc.WriteString(warnStyle.Render("⟳ Updating..."))
	} else if resolved, ok := CheckYtDlpInstalled(strings.TrimSpace(m.ytdlpInput.Value())); ok {
		verInfo := ""
		if m.ytdlpVersion != "" {
			verInfo = " (" + m.ytdlpVersion + ")"
		}
		yc.WriteString(successStyle.Render("✓ " + resolved + verInfo))
	} else {
		yc.WriteString(errStyle.Render("✖ Not found (Ctrl+U to auto-download)"))
	}
	yc.WriteString("\n" + m.ytdlpInput.View())
	out.WriteString(ytBox.Render(yc.String()) + "\n")

	out.WriteString("  " + successStyle.Render("Press [Enter] or [Ctrl+S] to save settings and return to Download view."))
	return out.String()
}

func (m model) formatStatusBadge(s JobStatus) string {
	switch s {
	case StatusPending:
		return warnStyle.Render("⏸ Ready (Press Enter/'s' to start)")
	case StatusCompleted:
		return successStyle.Render("✓ Completed")
	case StatusDownloading:
		return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#38BDF8")).Render("↓ Downloading")
	case StatusMerging:
		return warnStyle.Render("⚙ Processing/Merging")
	case StatusFetching:
		return warnStyle.Render("⟳ Fetching Info")
	case StatusQueued:
		return subtleStyle.Render("• Queued")
	case StatusFailed:
		return errStyle.Render("✖ Failed")
	case StatusCancelled:
		return subtleStyle.Render("⊘ Cancelled")
	default:
		return string(s)
	}
}

