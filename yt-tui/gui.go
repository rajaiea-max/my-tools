package main

// gui.go — a regular windowed interface for yt-tui.
//
// It starts a small web server on 127.0.0.1 (random port, random access token),
// serves an embedded HTML page and opens it in an app-style window
// (Edge / Chrome "--app" mode, falling back to the default browser).
// All downloading goes through the same code the TUI uses (downloader.go,
// config.go, cookies.go, queue_store.go, updater.go).

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed gui_index.html
var guiIndexHTML []byte

// ---------- JSON shapes sent to the page ----------

type guiJob struct {
	ID         int       `json:"id"`
	URL        string    `json:"url"`
	Title      string    `json:"title"`
	Channel    string    `json:"channel"`
	Duration   string    `json:"duration"`
	Quality    string    `json:"quality"`
	IsAudio    bool      `json:"isAudio"`
	SaveDir    string    `json:"saveDir"`
	Status     JobStatus `json:"status"`
	Percent    float64   `json:"percent"`
	Speed      string    `json:"speed"`
	ETA        string    `json:"eta"`
	Size       string    `json:"size"`
	OutputFile string    `json:"outputFile"`
	Error      string    `json:"error"`
}

type guiPreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	IsAudio     bool   `json:"isAudio"`
}

type guiCookieOpt struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type guiYtDlp struct {
	Checking bool   `json:"checking"`
	Ready    bool   `json:"ready"`
	Version  string `json:"version"`
	Path     string `json:"path"`
	Error    string `json:"error"`
}

type guiEvent struct {
	Type  string      `json:"type"` // jobs | ytdlp | toast | config
	Jobs  []guiJob    `json:"jobs,omitempty"`
	YtDlp *guiYtDlp   `json:"ytdlp,omitempty"`
	Toast string      `json:"toast,omitempty"`
	Level string      `json:"level,omitempty"` // info | ok | warn | err
	Cfg   *Config     `json:"config,omitempty"`
	Extra interface{} `json:"extra,omitempty"`
}

// ---------- server state ----------

type guiServer struct {
	mu        sync.Mutex
	cfg       Config
	jobs      []*DownloadJob
	gens      map[int]int // job ID -> run generation (ignores stale workers after restart)
	nextJobID int
	ytdlp     guiYtDlp
	lastClip  string

	token string

	clientsMu   sync.Mutex
	clients     map[chan []byte]struct{}
	everClient  bool
	lastClientT time.Time
}

func newGUIServer() *guiServer {
	cfg := LoadConfig()
	jobs := LoadQueue(cfg)
	next := 1
	for _, j := range jobs {
		if j.ID >= next {
			next = j.ID + 1
		}
	}
	_, has := CheckYtDlpInstalled(cfg.YtDlpPath)
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return &guiServer{
		cfg:       cfg,
		jobs:      jobs,
		gens:      map[int]int{},
		nextJobID: next,
		ytdlp:     guiYtDlp{Checking: true, Ready: has},
		token:     hex.EncodeToString(buf),
		clients:   map[chan []byte]struct{}{},
	}
}

func toGUIJob(j *DownloadJob) guiJob {
	return guiJob{
		ID: j.ID, URL: j.URL, Title: j.Title, Channel: j.Channel, Duration: j.Duration,
		Quality: j.Quality.ID, IsAudio: j.Quality.IsAudio, SaveDir: j.SaveDir,
		Status: j.Status, Percent: j.Percent, Speed: j.Speed, ETA: j.ETA, Size: j.Size,
		OutputFile: j.OutputFile, Error: j.ErrorMsg,
	}
}

// snapshotLocked must be called with s.mu held.
func (s *guiServer) snapshotLocked() []guiJob {
	out := make([]guiJob, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, toGUIJob(j))
	}
	return out
}

func (s *guiServer) findLocked(id int) (*DownloadJob, int) {
	for i, j := range s.jobs {
		if j.ID == id {
			return j, i
		}
	}
	return nil, -1
}

// ---------- events (Server-Sent Events) ----------

func (s *guiServer) broadcast(ev guiEvent) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.clientsMu.Lock()
	defer s.clientsMu.Unlock()
	for ch := range s.clients {
		select {
		case ch <- data:
		default: // slow client; it will catch up with the next full snapshot
		}
	}
}

func (s *guiServer) pushJobs() {
	s.mu.Lock()
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast(guiEvent{Type: "jobs", Jobs: snap})
}

func (s *guiServer) toast(level, msg string) {
	s.broadcast(guiEvent{Type: "toast", Toast: msg, Level: level})
}

// ---------- job logic (mirrors the TUI model) ----------

func (s *guiServer) addJobLocked(url string, preset QualityPreset) (*DownloadJob, bool) {
	for _, j := range s.jobs {
		if j.URL == url && (j.Status == StatusPending || j.Status == StatusQueued ||
			j.Status == StatusDownloading || j.Status == StatusFetching || j.Status == StatusMerging) {
			return j, false
		}
	}
	job := &DownloadJob{
		ID: s.nextJobID, URL: url, Title: url, Quality: preset,
		SaveDir: s.cfg.DownloadDirForPreset(preset), Status: StatusPending, CreatedAt: time.Now(),
	}
	s.nextJobID++
	s.jobs = append([]*DownloadJob{job}, s.jobs...)
	_ = SaveQueue(s.jobs)
	return job, true
}

func (s *guiServer) startJobLocked(job *DownloadJob) bool {
	if job == nil {
		return false
	}
	switch job.Status {
	case StatusQueued, StatusFetching, StatusDownloading, StatusMerging:
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	job.CancelFunc = cancel
	job.Status = StatusQueued
	job.Percent = 0
	job.Speed, job.ETA, job.Size, job.ErrorMsg, job.OutputFile = "", "", "", "", ""
	job.SaveDir = s.cfg.DownloadDirForPreset(job.Quality)
	s.gens[job.ID]++
	gen := s.gens[job.ID]
	_ = SaveQueue(s.jobs)

	// Each run gets its own hub so a cancelled/old run can never overwrite a new one.
	hub := NewProgressHub()
	jobCopy := *job
	cfg := s.cfg
	StartDownloadWorker(ctx, hub, cfg, &jobCopy)
	go func() {
		for msg := range hub.ch {
			if done := s.applyProgress(gen, msg); done {
				return
			}
		}
	}()
	return true
}

// applyProgress returns true when the run has finished.
func (s *guiServer) applyProgress(gen int, msg JobProgressMsg) bool {
	terminal := msg.Status == StatusCompleted || msg.Status == StatusFailed || msg.Status == StatusCancelled
	s.mu.Lock()
	j, _ := s.findLocked(msg.JobID)
	if j == nil || s.gens[msg.JobID] != gen || (j.Status == StatusCancelled && msg.Status != StatusCancelled) {
		s.mu.Unlock()
		return terminal
	}
	prev := j.Status
	if msg.Title != "" && !strings.HasPrefix(msg.Title, "Auto-downloading") {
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
	if terminal {
		j.CancelFunc = nil
	}
	changed := j.Status != prev
	title := j.Title
	if changed {
		_ = SaveQueue(s.jobs)
	}
	s.mu.Unlock()

	s.pushJobs()
	if changed {
		switch j.Status {
		case StatusCompleted:
			s.toast("ok", "تم التنزيل: "+title)
		case StatusFailed:
			s.toast("err", "فشل التنزيل: "+title)
		}
	}
	return terminal
}

func (s *guiServer) fetchMeta(url string) VideoMetadataMsg {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	res := FetchMetadataCmd(cfg, url)()
	meta, _ := res.(VideoMetadataMsg)
	if meta.Err == nil && meta.Title != "" {
		s.mu.Lock()
		updated := false
		for _, j := range s.jobs {
			if j.URL == url && (j.Title == "" || j.Title == j.URL || j.Channel == "") {
				j.Title, j.Duration, j.Channel = meta.Title, meta.Duration, meta.Channel
				updated = true
			}
		}
		if updated {
			_ = SaveQueue(s.jobs)
		}
		s.mu.Unlock()
		if updated {
			s.pushJobs()
		}
	}
	return meta
}

func (s *guiServer) ensureYtDlp(force bool) {
	s.mu.Lock()
	s.ytdlp.Checking = true
	path := s.cfg.YtDlpPath
	st := s.ytdlp
	s.mu.Unlock()
	s.broadcast(guiEvent{Type: "ytdlp", YtDlp: &st})

	res, _ := EnsureAndUpdateYtDlpCmd(path, force)().(YtDlpStatusMsg)

	s.mu.Lock()
	s.ytdlp.Checking = false
	if res.Err != nil {
		s.ytdlp.Ready = false
		s.ytdlp.Error = res.Err.Error()
	} else {
		s.ytdlp.Ready = res.Ready
		s.ytdlp.Version = res.Version
		s.ytdlp.Path = res.BinPath
		s.ytdlp.Error = ""
		if res.BinPath != "" && (s.cfg.YtDlpPath == "" || s.cfg.YtDlpPath == "yt-dlp") {
			s.cfg.YtDlpPath = res.BinPath
			_ = SaveConfig(s.cfg)
		}
	}
	st = s.ytdlp
	cfg := s.cfg
	var missing []string
	for _, j := range s.jobs {
		if j.Title == j.URL {
			missing = append(missing, j.URL)
		}
	}
	s.mu.Unlock()

	s.broadcast(guiEvent{Type: "ytdlp", YtDlp: &st})
	s.broadcast(guiEvent{Type: "config", Cfg: &cfg})
	if res.Err != nil {
		s.toast("err", "تعذّر تجهيز yt-dlp: "+res.Err.Error())
	} else if force && res.Message != "" {
		s.toast("ok", res.Message)
	}
	for _, u := range missing {
		go s.fetchMeta(u)
	}
}

func (s *guiServer) clipboardWatcher() {
	for {
		time.Sleep(1500 * time.Millisecond)
		s.mu.Lock()
		auto := s.cfg.AutoClipboard
		s.mu.Unlock()
		if !auto {
			continue
		}
		url, ok := ReadClipboardYouTubeURL()
		if !ok {
			continue
		}
		s.mu.Lock()
		if url == s.lastClip {
			s.mu.Unlock()
			continue
		}
		s.lastClip = url
		job, added := s.addJobLocked(url, GetPresetByID(s.cfg.DefaultQuality))
		s.mu.Unlock()
		if added && job != nil {
			s.pushJobs()
			s.toast("info", "تمت إضافة رابط من الحافظة للقائمة")
			go s.fetchMeta(url)
		}
	}
}

// ---------- HTTP ----------

func (s *guiServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t := r.Header.Get("X-Token")
		if t == "" {
			t = r.URL.Query().Get("t")
		}
		if t != s.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v interface{}) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v)
}

func (s *guiServer) handleState(w http.ResponseWriter, r *http.Request) {
	presets := make([]guiPreset, 0, len(QualityPresets))
	for _, p := range QualityPresets {
		presets = append(presets, guiPreset{p.ID, p.Name, p.Description, p.IsAudio})
	}
	cookies := make([]guiCookieOpt, 0, len(CookieOptions))
	for _, c := range CookieOptions {
		cookies = append(cookies, guiCookieOpt{c.ID, c.Name, c.Description})
	}
	s.mu.Lock()
	resp := map[string]interface{}{
		"config":  s.cfg,
		"presets": presets,
		"cookies": cookies,
		"jobs":    s.snapshotLocked(),
		"ytdlp":   s.ytdlp,
		"os":      runtime.GOOS,
	}
	s.mu.Unlock()
	writeJSON(w, resp)
}

func (s *guiServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan []byte, 64)
	s.clientsMu.Lock()
	s.clients[ch] = struct{}{}
	s.everClient = true
	s.clientsMu.Unlock()
	defer func() {
		s.clientsMu.Lock()
		delete(s.clients, ch)
		s.lastClientT = time.Now()
		s.clientsMu.Unlock()
	}()

	fmt.Fprint(w, ": hello\n\n")
	flusher.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case data := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *guiServer) handleMeta(w http.ResponseWriter, r *http.Request) {
	url := strings.TrimSpace(r.URL.Query().Get("url"))
	if !IsYouTubeURL(url) {
		writeJSON(w, map[string]string{"error": "رابط يوتيوب غير صالح"})
		return
	}
	meta := s.fetchMeta(url)
	resp := map[string]string{"title": meta.Title, "channel": meta.Channel, "duration": meta.Duration}
	if meta.Err != nil {
		resp["error"] = meta.Err.Error()
	}
	writeJSON(w, resp)
}

func (s *guiServer) handleAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL     string `json:"url"`
		Quality string `json:"quality"`
		Start   bool   `json:"start"`
	}
	if err := readJSON(r, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	url := strings.TrimSpace(req.URL)
	if !IsYouTubeURL(url) {
		writeJSON(w, map[string]string{"error": "رابط يوتيوب غير صالح"})
		return
	}
	preset := GetPresetByID(req.Quality)

	s.mu.Lock()
	job, added := s.addJobLocked(url, preset)
	if !added && job.Status == StatusPending {
		// Same behaviour as the TUI: update quality of the existing ready item.
		job.Quality = preset
		job.SaveDir = s.cfg.DownloadDirForPreset(preset)
		_ = SaveQueue(s.jobs)
	}
	started := false
	if req.Start {
		started = s.startJobLocked(job)
	}
	needMeta := job.Title == job.URL
	id := job.ID
	s.mu.Unlock()

	s.pushJobs()
	if needMeta && !req.Start {
		go s.fetchMeta(url)
	}
	writeJSON(w, map[string]interface{}{"id": id, "added": added, "started": started})
}

// /api/jobs/{id}/{action}
func (s *guiServer) handleJobAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/jobs/"), "/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.Atoi(parts[0])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	action := parts[1]

	s.mu.Lock()
	job, idx := s.findLocked(id)
	if job == nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	result := map[string]interface{}{"ok": true}
	switch action {
	case "start":
		result["ok"] = s.startJobLocked(job)
	case "cancel":
		if job.CancelFunc != nil {
			job.CancelFunc()
			job.CancelFunc = nil
		}
		job.Status = StatusCancelled
		_ = SaveQueue(s.jobs)
	case "remove":
		if job.CancelFunc != nil {
			job.CancelFunc()
		}
		s.jobs = append(s.jobs[:idx], s.jobs[idx+1:]...)
		_ = SaveQueue(s.jobs)
	case "quality":
		var req struct {
			Quality string `json:"quality"`
		}
		_ = readJSON(r, &req)
		if job.Status == StatusPending || job.Status == StatusFailed || job.Status == StatusCancelled {
			job.Quality = GetPresetByID(req.Quality)
			job.SaveDir = s.cfg.DownloadDirForPreset(job.Quality)
			_ = SaveQueue(s.jobs)
		}
	case "open":
		target := job.SaveDir
		file := job.OutputFile
		s.mu.Unlock()
		openInFileManager(target, file)
		writeJSON(w, result)
		return
	default:
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	s.mu.Unlock()
	s.pushJobs()
	writeJSON(w, result)
}

func (s *guiServer) handleStartAll(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	n := 0
	for _, j := range s.jobs {
		if j.Status == StatusPending && s.startJobLocked(j) {
			n++
		}
	}
	s.mu.Unlock()
	s.pushJobs()
	writeJSON(w, map[string]int{"started": n})
}

func (s *guiServer) handleClearDone(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	kept := s.jobs[:0]
	for _, j := range s.jobs {
		if j.Status != StatusCompleted {
			kept = append(kept, j)
		}
	}
	s.jobs = kept
	_ = SaveQueue(s.jobs)
	s.mu.Unlock()
	s.pushJobs()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *guiServer) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in Config
	if err := readJSON(r, &in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.cfg.DefaultQuality = GetPresetByID(in.DefaultQuality).ID
	if v := strings.TrimSpace(in.VideoDownloadDir); v != "" {
		s.cfg.VideoDownloadDir = v
	}
	if v := strings.TrimSpace(in.AudioDownloadDir); v != "" {
		s.cfg.AudioDownloadDir = v
	}
	s.cfg.CookieSource = CookieOptions[GetCookieOptionIndex(in.CookieSource)].ID
	s.cfg.CookiePath = strings.TrimSpace(in.CookiePath)
	s.cfg.AutoClipboard = in.AutoClipboard
	if v := strings.TrimSpace(in.YtDlpPath); v != "" {
		s.cfg.YtDlpPath = v
	}
	err := SaveConfig(s.cfg)
	for _, j := range s.jobs {
		if j.Status == StatusPending || j.Status == StatusFailed || j.Status == StatusCancelled {
			j.SaveDir = s.cfg.DownloadDirForPreset(j.Quality)
		}
	}
	_ = SaveQueue(s.jobs)
	cfg := s.cfg
	s.mu.Unlock()

	_, cookieDesc, cookieErr := BuildCookieArgs(cfg)
	resp := map[string]interface{}{"ok": err == nil, "config": cfg, "cookie": cookieDesc}
	if err != nil {
		resp["error"] = err.Error()
	} else if cookieErr != nil {
		resp["warning"] = cookieErr.Error()
	}
	s.pushJobs()
	writeJSON(w, resp)
}

func (s *guiServer) handleClipboard(w http.ResponseWriter, r *http.Request) {
	url, ok := ReadClipboardYouTubeURL()
	if ok {
		s.mu.Lock()
		s.lastClip = url // don't let the watcher add it a second time
		s.mu.Unlock()
	}
	writeJSON(w, map[string]interface{}{"url": url, "ok": ok, "raw": ReadClipboardRaw()})
}

func (s *guiServer) handleYtDlpUpdate(w http.ResponseWriter, r *http.Request) {
	go s.ensureYtDlp(true)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *guiServer) handlePickFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Start string `json:"start"`
	}
	_ = readJSON(r, &req)
	path, err := pickFolderDialog(req.Start)
	resp := map[string]string{"path": path}
	if err != nil {
		resp["error"] = err.Error()
	}
	writeJSON(w, resp)
}

func (s *guiServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("t") != s.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(guiIndexHTML)
	})
	post := func(h http.HandlerFunc) http.HandlerFunc {
		return s.auth(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			h(w, r)
		})
	}
	mux.HandleFunc("/api/state", s.auth(s.handleState))
	mux.HandleFunc("/api/events", s.auth(s.handleEvents))
	mux.HandleFunc("/api/meta", s.auth(s.handleMeta))
	mux.HandleFunc("/api/clipboard", s.auth(s.handleClipboard))
	mux.HandleFunc("/api/add", post(s.handleAdd))
	mux.HandleFunc("/api/jobs/", post(s.handleJobAction))
	mux.HandleFunc("/api/start-all", post(s.handleStartAll))
	mux.HandleFunc("/api/clear-done", post(s.handleClearDone))
	mux.HandleFunc("/api/settings", post(s.handleSettings))
	mux.HandleFunc("/api/ytdlp-update", post(s.handleYtDlpUpdate))
	mux.HandleFunc("/api/pick-folder", post(s.handlePickFolder))
	return mux
}

// exitWhenWindowClosed stops the program once the window has been closed
// (no connected page for a while), after saving the queue.
func (s *guiServer) exitWhenWindowClosed() {
	for {
		time.Sleep(3 * time.Second)
		s.clientsMu.Lock()
		idle := s.everClient && len(s.clients) == 0 && time.Since(s.lastClientT) > 12*time.Second
		s.clientsMu.Unlock()
		if idle {
			s.mu.Lock()
			for _, j := range s.jobs {
				if j.CancelFunc != nil {
					j.CancelFunc()
				}
			}
			_ = SaveQueue(s.jobs)
			s.mu.Unlock()
			os.Exit(0)
		}
	}
}

func runGUI() error {
	s := newGUIServer()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s/?t=%s", ln.Addr().String(), s.token)

	go s.ensureYtDlp(false)
	go s.clipboardWatcher()
	go s.exitWhenWindowClosed()
	for _, j := range s.jobs {
		if j.Title == j.URL {
			go s.fetchMeta(j.URL)
		}
	}

	fmt.Println("yt-tui GUI running at:", url)
	go func() {
		time.Sleep(300 * time.Millisecond)
		openAppWindow(url)
	}()
	return http.Serve(ln, s.routes())
}

// ---------- OS helpers ----------

func openAppWindow(url string) {
	var browsers []string
	switch runtime.GOOS {
	case "windows":
		pf := os.Getenv("ProgramFiles")
		pf86 := os.Getenv("ProgramFiles(x86)")
		local := os.Getenv("LOCALAPPDATA")
		browsers = []string{
			filepath.Join(pf86, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(pf, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(pf, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(pf86, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(local, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(pf, `BraveSoftware\Brave-Browser\Application\brave.exe`),
		}
	case "darwin":
		browsers = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	default:
		for _, b := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge", "brave-browser"} {
			if p, err := exec.LookPath(b); err == nil {
				browsers = append(browsers, p)
			}
		}
	}
	profile := filepath.Join(appConfigDir(), "gui-window")
	for _, b := range browsers {
		if info, err := os.Stat(b); err == nil && !info.IsDir() {
			cmd := exec.Command(b, "--app="+url, "--user-data-dir="+profile,
				"--window-size=1100,780", "--no-first-run", "--no-default-browser-check")
			if cmd.Start() == nil {
				return
			}
		}
	}
	// Fallback: default browser tab
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}

func openInFileManager(dir, file string) {
	if file != "" {
		if _, err := os.Stat(file); err == nil {
			switch runtime.GOOS {
			case "windows":
				_ = exec.Command("explorer", "/select,", file).Start()
				return
			case "darwin":
				_ = exec.Command("open", "-R", file).Start()
				return
			}
			dir = filepath.Dir(file)
		}
	}
	_ = os.MkdirAll(dir, 0755)
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("explorer", dir).Start()
	case "darwin":
		_ = exec.Command("open", dir).Start()
	default:
		_ = exec.Command("xdg-open", dir).Start()
	}
}

func pickFolderDialog(start string) (string, error) {
	switch runtime.GOOS {
	case "windows":
		ps := `Add-Type -AssemblyName System.Windows.Forms;` +
			`$f = New-Object System.Windows.Forms.FolderBrowserDialog;` +
			`$f.ShowNewFolderButton = $true;` +
			`$f.SelectedPath = $env:YT_PICK_START;` +
			`$o = New-Object System.Windows.Forms.Form -Property @{TopMost=$true};` +
			`if ($f.ShowDialog($o) -eq 'OK') { [Console]::OutputEncoding=[Text.Encoding]::UTF8; Write-Output $f.SelectedPath }`
		cmd := exec.Command("powershell", "-NoProfile", "-STA", "-Command", ps)
		cmd.Env = append(os.Environ(), "YT_PICK_START="+start)
		hideWindow(cmd)
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	case "darwin":
		out, err := exec.Command("osascript", "-e", `POSIX path of (choose folder)`).Output()
		return strings.TrimSpace(string(out)), err
	default:
		if p, err := exec.LookPath("zenity"); err == nil {
			out, err := exec.Command(p, "--file-selection", "--directory").Output()
			return strings.TrimSpace(string(out)), err
		}
		return "", fmt.Errorf("no folder dialog available; type the path instead")
	}
}
