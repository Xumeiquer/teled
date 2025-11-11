package downloader

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zelenin/go-tdlib/client"
	"github.com/Xumeiquer/teled/internal/telegram"
)

type DownloadStatus string

const (
	StatusPending   DownloadStatus = "pending"
	StatusDownloading DownloadStatus = "downloading"
	StatusCompleted   DownloadStatus = "completed"
	StatusFailed      DownloadStatus = "failed"
)

type DownloadTask struct {
	ID          string         `json:"id"`
	ChatID      int64          `json:"chat_id"`
	MessageID   int64          `json:"message_id"`
	FileID      int32          `json:"file_id"`
	FileName    string         `json:"file_name"`
	FilePath    string         `json:"file_path"`
	Status      DownloadStatus `json:"status"`
	Progress    float64        `json:"progress"`
	Error       string         `json:"error,omitempty"`
	StartedAt   time.Time      `json:"started_at"`
	CompletedAt *time.Time     `json:"completed_at,omitempty"`
}

type Downloader struct {
	telegramClient *telegram.Client
	downloadDir    string
	tasks          map[string]*DownloadTask
	mu             sync.RWMutex
	updateCallback func(*DownloadTask)
}

func NewDownloader(tgClient *telegram.Client, downloadDir string) (*Downloader, error) {
	// Create download directory if it doesn't exist
	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create download directory: %w", err)
	}

	return &Downloader{
		telegramClient: tgClient,
		downloadDir:    downloadDir,
		tasks:          make(map[string]*DownloadTask),
	}, nil
}

func (d *Downloader) SetUpdateCallback(callback func(*DownloadTask)) {
	d.updateCallback = callback
}

func (d *Downloader) GetTask(taskID string) (*DownloadTask, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	task, exists := d.tasks[taskID]
	return task, exists
}

func (d *Downloader) GetAllTasks() []*DownloadTask {
	d.mu.RLock()
	defer d.mu.RUnlock()
	tasks := make([]*DownloadTask, 0, len(d.tasks))
	for _, task := range d.tasks {
		tasks = append(tasks, task)
	}
	return tasks
}

func (d *Downloader) DownloadMessage(ctx context.Context, chatID int64, messageID int64) (string, error) {
	// Get message
	message, err := d.telegramClient.GetMessage(ctx, chatID, messageID)
	if err != nil {
		return "", fmt.Errorf("failed to get message: %w", err)
	}

	// Get file from message
	file, err := d.telegramClient.GetMessageFile(ctx, message)
	if err != nil {
		return "", fmt.Errorf("failed to get file from message: %w", err)
	}

	// Generate task ID
	taskID := fmt.Sprintf("%d_%d", chatID, messageID)

	// Create download task
	task := &DownloadTask{
		ID:        taskID,
		ChatID:    chatID,
		MessageID: messageID,
		FileID:    file.Id,
		FileName:  file.Local.Path,
		Status:    StatusPending,
		Progress:  0,
		StartedAt: time.Now(),
	}

	d.mu.Lock()
	d.tasks[taskID] = task
	d.mu.Unlock()

	// Start download in goroutine
	go d.downloadFile(ctx, task, file)

	return taskID, nil
}

func (d *Downloader) DownloadFile(ctx context.Context, fileID int32, fileName string) (string, error) {
	// Get file info
	file, err := d.telegramClient.GetFile(ctx, fileID)
	if err != nil {
		return "", fmt.Errorf("failed to get file: %w", err)
	}

	// Generate task ID
	taskID := fmt.Sprintf("file_%d", fileID)

	// Create download task
	task := &DownloadTask{
		ID:        taskID,
		FileID:    fileID,
		FileName:  fileName,
		Status:    StatusPending,
		Progress:  0,
		StartedAt: time.Now(),
	}

	if fileName == "" {
		task.FileName = file.Local.Path
	}

	d.mu.Lock()
	d.tasks[taskID] = task
	d.mu.Unlock()

	// Start download in goroutine
	go d.downloadFile(ctx, task, file)

	return taskID, nil
}

func (d *Downloader) downloadFile(ctx context.Context, task *DownloadTask, file *client.File) {
	d.updateTaskStatus(task, StatusDownloading, 0, "")

	// Start download
	_, err := d.telegramClient.DownloadFile(ctx, file.Id, 1)
	if err != nil {
		d.updateTaskStatus(task, StatusFailed, 0, err.Error())
		return
	}

	// Monitor download progress
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			d.updateTaskStatus(task, StatusFailed, task.Progress, ctx.Err().Error())
			return
		case <-ticker.C:
			// Get updated file info
			updatedFile, err := d.telegramClient.GetFile(ctx, file.Id)
			if err != nil {
				log.Printf("Error getting file update: %v", err)
				continue
			}

			// Calculate progress
			var progress float64
			if updatedFile.ExpectedSize > 0 {
				progress = float64(updatedFile.Local.DownloadedSize) / float64(updatedFile.ExpectedSize) * 100
			}

			task.Progress = progress
			task.FilePath = updatedFile.Local.Path

			if d.updateCallback != nil {
				d.updateCallback(task)
			}

			// Check if download is complete
			if updatedFile.Local.IsDownloadingCompleted {
				d.finalizeDownload(task, updatedFile)
				return
			}
		}
	}
}

func (d *Downloader) finalizeDownload(task *DownloadTask, file *client.File) {
	// Copy file to download directory
	sourcePath := file.Local.Path
	if sourcePath == "" {
		d.updateTaskStatus(task, StatusFailed, task.Progress, "file path is empty")
		return
	}

	// Determine destination filename
	destFileName := task.FileName
	if destFileName == "" {
		destFileName = filepath.Base(sourcePath)
	}

	destPath := filepath.Join(d.downloadDir, destFileName)

	// Ensure unique filename
	destPath = d.ensureUniquePath(destPath)

	// Copy file
	if err := d.copyFile(sourcePath, destPath); err != nil {
		d.updateTaskStatus(task, StatusFailed, task.Progress, fmt.Sprintf("failed to copy file: %v", err))
		return
	}

	now := time.Now()
	task.FilePath = destPath
	task.CompletedAt = &now
	d.updateTaskStatus(task, StatusCompleted, 100, "")
}

func (d *Downloader) ensureUniquePath(path string) string {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path
	}

	dir := filepath.Dir(path)
	ext := filepath.Ext(path)
	name := filepath.Base(path[:len(path)-len(ext)])

	counter := 1
	for {
		newPath := filepath.Join(dir, fmt.Sprintf("%s_%d%s", name, counter, ext))
		if _, err := os.Stat(newPath); os.IsNotExist(err) {
			return newPath
		}
		counter++
	}
}

func (d *Downloader) copyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	destFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destFile.Close()

	_, err = io.Copy(destFile, sourceFile)
	return err
}

func (d *Downloader) updateTaskStatus(task *DownloadTask, status DownloadStatus, progress float64, errorMsg string) {
	d.mu.Lock()
	task.Status = status
	task.Progress = progress
	task.Error = errorMsg
	d.mu.Unlock()

	if d.updateCallback != nil {
		d.updateCallback(task)
	}
}

func (d *Downloader) DownloadChatHistory(ctx context.Context, chatID int64, limit int32) error {
	// Use the last message ID for pagination instead of offset
	// TDLib requires offset to be non-positive when fromMessageId is 0
	fromMessageID := int64(0)
	batchSize := int32(100)

	for {
		messages, err := d.telegramClient.GetChatHistory(ctx, chatID, fromMessageID, 0, batchSize)
		if err != nil {
			return fmt.Errorf("failed to get chat history: %w", err)
		}

		if len(messages.Messages) == 0 {
			break
		}

		// Download files from messages
		for _, msg := range messages.Messages {
			if msg.Content == nil {
				continue
			}

			// Check if message has downloadable content
			_, err := d.telegramClient.GetMessageFile(ctx, msg)
			if err == nil {
				// Message has a file, download it
				_, _ = d.DownloadMessage(ctx, chatID, msg.Id)
			}
		}

		// Use the oldest message ID (last in the slice) as the fromMessageID for next iteration
		// This allows us to paginate backwards through history
		if len(messages.Messages) > 0 {
			fromMessageID = messages.Messages[len(messages.Messages)-1].Id
		}

		if len(messages.Messages) < int(batchSize) {
			break
		}

		// Small delay to avoid rate limiting
		time.Sleep(100 * time.Millisecond)
	}

	return nil
}

