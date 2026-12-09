package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type persistedJob struct {
	URL       string    `json:"url"`
	Title     string    `json:"title,omitempty"`
	Channel   string    `json:"channel,omitempty"`
	Duration  string    `json:"duration,omitempty"`
	QualityID string    `json:"quality_id"`
	SaveDir   string    `json:"save_dir,omitempty"`
	Status    JobStatus `json:"status"`
	ErrorMsg  string    `json:"error_msg,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func queueFilePath() string {
	dir := appConfigDir()
	if dir == "." {
		return "yt-tui-queue.json"
	}
	return filepath.Join(dir, "queue.json")
}

// SaveQueue persists all jobs that have not completed (ready, queued, downloading,
// processing, failed, cancelled) so they are restored on next launch.
func SaveQueue(jobs []*DownloadJob) error {
	return SaveQueueToFile(queueFilePath(), jobs)
}

func SaveQueueToFile(path string, jobs []*DownloadJob) error {
	saved := make([]persistedJob, 0, len(jobs))
	for _, j := range jobs {
		if j == nil || j.URL == "" || j.Status == StatusCompleted {
			continue
		}
		// Any in-flight download is persisted as Ready so reopening lets the user resume it.
		status := j.Status
		if status == StatusQueued || status == StatusFetching || status == StatusDownloading || status == StatusMerging {
			status = StatusPending
		}
		saved = append(saved, persistedJob{
			URL:       j.URL,
			Title:     j.Title,
			Channel:   j.Channel,
			Duration:  j.Duration,
			QualityID: j.Quality.ID,
			SaveDir:   j.SaveDir,
			Status:    status,
			ErrorMsg:  j.ErrorMsg,
			CreatedAt: j.CreatedAt,
		})
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}

	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// Windows fallback if rename fails across an existing file
		_ = os.Remove(path)
		if err2 := os.Rename(tmpPath, path); err2 != nil {
			_ = os.Remove(tmpPath)
			return os.WriteFile(path, data, 0644)
		}
	}
	return nil
}

// LoadQueue restores unfinished jobs saved in queue.json.
func LoadQueue(cfg Config) []*DownloadJob {
	return LoadQueueFromFile(queueFilePath(), cfg)
}

func LoadQueueFromFile(path string, cfg Config) []*DownloadJob {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var saved []persistedJob
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil
	}

	jobs := make([]*DownloadJob, 0, len(saved))
	for i, pj := range saved {
		if pj.URL == "" {
			continue
		}
		preset := GetPresetByID(pj.QualityID)
		title := pj.Title
		if title == "" {
			title = pj.URL
		}
		status := pj.Status
		if status == "" || status == StatusQueued || status == StatusFetching || status == StatusDownloading || status == StatusMerging {
			status = StatusPending
		}
		saveDir := pj.SaveDir
		if saveDir == "" {
			saveDir = cfg.DownloadDirForPreset(preset)
		}
		createdAt := pj.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now()
		}
		jobs = append(jobs, &DownloadJob{
			ID:        i + 1,
			URL:       pj.URL,
			Title:     title,
			Channel:   pj.Channel,
			Duration:  pj.Duration,
			Quality:   preset,
			SaveDir:   saveDir,
			Status:    status,
			ErrorMsg:  pj.ErrorMsg,
			CreatedAt: createdAt,
		})
	}
	return jobs
}
