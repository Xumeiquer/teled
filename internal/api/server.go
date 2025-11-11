package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Xumeiquer/teled/internal/downloader"
	"github.com/Xumeiquer/teled/internal/telegram"
	"github.com/zelenin/go-tdlib/client"
)

type Server struct {
	telegramClient *telegram.Client
	downloader     *downloader.Downloader
	httpServer     *http.Server
	// Cache for last message IDs per chat for pagination
	lastMessageIDs map[int64]int64
	lastMessageMu  sync.RWMutex
}

type ErrorResponse struct {
	Error string `json:"error"`
}

type ChatResponse struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Type        string `json:"type"`
	Username    string `json:"username,omitempty"`
	Description string `json:"description,omitempty"`
	MemberCount int32  `json:"member_count,omitempty"`
}

type MessageResponse struct {
	ID              int64  `json:"id"`
	ChatID          int64  `json:"chat_id"`
	Text            string `json:"text,omitempty"`
	HasFile         bool   `json:"has_file"`
	Date            int64  `json:"date"`
	MediaType       string `json:"media_type,omitempty"`        // Only set for media messages
	FileName        string `json:"file_name,omitempty"`         // File name if available
	FileSize        int64  `json:"file_size,omitempty"`         // File size in bytes if available
	FileID          int32  `json:"file_id,omitempty"`           // File ID if available
	ThumbnailFileID int32  `json:"thumbnail_file_id,omitempty"` // Thumbnail file ID if available
}

type DownloadTaskResponse struct {
	ID          string     `json:"id"`
	ChatID      int64      `json:"chat_id,omitempty"`
	MessageID   int64      `json:"message_id,omitempty"`
	FileID      int32      `json:"file_id"`
	FileName    string     `json:"file_name"`
	FilePath    string     `json:"file_path"`
	Status      string     `json:"status"`
	Progress    float64    `json:"progress"`
	Error       string     `json:"error,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

func NewServer(tgClient *telegram.Client, dl *downloader.Downloader, port int) *Server {
	s := &Server{
		telegramClient: tgClient,
		downloader:     dl,
		lastMessageIDs: make(map[int64]int64),
	}

	mux := http.NewServeMux()

	// CORS middleware
	corsHandler := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusOK)
				return
			}
			next(w, r)
		}
	}

	// Health check
	mux.HandleFunc("/health", corsHandler(s.handleHealth))

	// Chat endpoints
	mux.HandleFunc("/api/chats", corsHandler(s.handleGetChats))
	mux.HandleFunc("/api/chats/search", corsHandler(s.handleSearchChats))
	mux.HandleFunc("/api/chats/", corsHandler(s.handleChatRoutes))

	// Message endpoints
	mux.HandleFunc("/api/messages/", corsHandler(s.handleMessageRoutes))

	// Download task endpoints
	mux.HandleFunc("/api/downloads", corsHandler(s.handleGetDownloads))
	mux.HandleFunc("/api/downloads/", corsHandler(s.handleGetDownload))
	mux.HandleFunc("/api/downloads/batch", corsHandler(s.handleBatchDownload))
	mux.HandleFunc("/api/files/", corsHandler(s.handleFileRoutes))

	// User info
	mux.HandleFunc("/api/me", corsHandler(s.handleGetMe))

	s.httpServer = &http.Server{
		Addr:    fmt.Sprintf(":%d", port),
		Handler: mux,
	}

	return s
}

func (s *Server) Start() error {
	log.Printf("Starting API server on %s", s.httpServer.Addr)
	return s.httpServer.ListenAndServe()
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) handleGetMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	user, err := s.telegramClient.GetMe(context.Background())
	if err != nil {
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get user info: %v", err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(user)
}

func (s *Server) handleGetChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	limit := int32(1000)
	loadAll := false
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.ParseInt(limitStr, 10, 32); err == nil {
			if l == 0 {
				// limit=0 means load all chats
				loadAll = true
			} else {
				limit = int32(l)
			}
		}
	}

	var chatIDs []int64
	var err error
	if loadAll {
		// Load all chats by iterating through the API
		chatIDs, err = s.telegramClient.GetAllChats(context.Background())
	} else {
		chatIDs, err = s.telegramClient.GetChats(context.Background(), limit)
	}
	if err != nil {
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get chats: %v", err))
		return
	}

	chats := make([]ChatResponse, 0, len(chatIDs))
	for _, chatID := range chatIDs {
		chat, err := s.telegramClient.GetChat(context.Background(), chatID)
		if err != nil {
			// Check if this is a known TDLib version mismatch issue with reactions
			errMsg := err.Error()
			if strings.Contains(errMsg, "TDLIB_VERSION_MISMATCH") || strings.Contains(errMsg, "reactions") || strings.Contains(errMsg, "interaction_info") {
				// Silently skip chats with version mismatch - this is expected behavior
				// Don't log the full error to reduce noise, just skip the chat
				continue
			}
			log.Printf("Failed to get chat %d: %v", chatID, err)
			continue
		}

		chatResp := s.chatToResponse(chat)
		chats = append(chats, chatResp)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(chats)
}

func (s *Server) handleSearchChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Get query parameter
	query := r.URL.Query().Get("query")
	if query == "" {
		s.sendError(w, http.StatusBadRequest, "query parameter is required")
		return
	}

	// Search within user's subscribed chats instead of public chats
	// Get all user chats and filter them locally
	queryLower := strings.ToLower(query)

	// Get all chats by iterating through the API
	chatIDs, err := s.telegramClient.GetAllChats(context.Background())
	if err != nil {
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get chats: %v", err))
		return
	}

	// Filter chats by search query
	chatResponses := make([]ChatResponse, 0)
	for _, chatID := range chatIDs {
		chat, err := s.telegramClient.GetChat(context.Background(), chatID)
		if err != nil {
			// Check if this is a known TDLib version mismatch issue with reactions
			errMsg := err.Error()
			if strings.Contains(errMsg, "TDLIB_VERSION_MISMATCH") || strings.Contains(errMsg, "reactions") || strings.Contains(errMsg, "interaction_info") {
				// Silently skip chats with version mismatch - this is expected behavior
				// Don't log the full error to reduce noise, just skip the chat
				continue
			}
			log.Printf("Failed to get chat %d: %v", chatID, err)
			continue
		}

		// Check if chat matches search query
		chatResp := s.chatToResponse(chat)
		matches := false

		// Search in title
		if strings.Contains(strings.ToLower(chatResp.Title), queryLower) {
			matches = true
		}

		// Search in username
		if chatResp.Username != "" && strings.Contains(strings.ToLower(chatResp.Username), queryLower) {
			matches = true
		}

		// Search in description
		if chatResp.Description != "" && strings.Contains(strings.ToLower(chatResp.Description), queryLower) {
			matches = true
		}

		if matches {
			chatResponses = append(chatResponses, chatResp)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(chatResponses)
}

func (s *Server) handleChatRoutes(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	// Route to appropriate handler based on path
	if hasSuffix(path, "/messages/search") {
		s.handleSearchChatMessages(w, r)
	} else if hasSuffix(path, "/media") {
		s.handleSearchChatMedia(w, r)
	} else if hasSuffix(path, "/messages") {
		s.handleChatMessages(w, r)
	} else if hasSuffix(path, "/download") {
		s.handleDownloadChat(w, r)
	} else {
		s.handleGetChat(w, r)
	}
}

func (s *Server) handleGetChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Check if this is a simple chat ID request (not messages or download)
	path := r.URL.Path
	if len(path) > len("/api/chats/") {
		remaining := path[len("/api/chats/"):]
		if remaining != "" && !contains(remaining, "/") {
			chatID, err := strconv.ParseInt(remaining, 10, 64)
			if err == nil {
				chat, err := s.telegramClient.GetChat(context.Background(), chatID)
				if err != nil {
					// Check if this is a known TDLib version mismatch issue with reactions
					errMsg := err.Error()
					if strings.Contains(errMsg, "TDLIB_VERSION_MISMATCH") || strings.Contains(errMsg, "reactions") || strings.Contains(errMsg, "interaction_info") {
						// Don't log the full error details - just return a user-friendly message
						s.sendError(w, http.StatusInternalServerError, "Failed to get chat due to TDLib version mismatch. This is a known issue with certain chat types. Please try accessing the chat messages directly.")
						return
					}
					s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get chat: %v", err))
					return
				}

				chatResp := s.chatToResponse(chat)

				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(chatResp)
				return
			}
		}
	}
	http.NotFound(w, r)
}

func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Check if path ends with /messages
	path := r.URL.Path
	if !hasSuffix(path, "/messages") {
		return
	}

	chatID, err := s.extractChatID(path)
	if err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid chat ID: %v", err))
		return
	}

	limit := int32(50)
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, parseErr := strconv.ParseInt(limitStr, 10, 32); parseErr == nil {
			limit = int32(l)
		}
	}

	offset := int32(0)
	fromMessageID := int64(0)

	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if o, parseErr := strconv.ParseInt(offsetStr, 10, 32); parseErr == nil {
			offset = int32(o)
		}
	}

	// TDLib requires offset to be non-positive (<= 0) when fromMessageId is 0
	// When offset == 0, we're starting fresh - clear the cache
	// Note: The GetChatHistoryWithReactionsFallback will handle converting offset=0 to -1
	// if needed for TDLib compatibility
	if offset == 0 {
		s.lastMessageMu.Lock()
		delete(s.lastMessageIDs, chatID)
		s.lastMessageMu.Unlock()
		// offset=0 will be handled in GetChatHistoryWithReactionsFallback
	} else if offset > 0 {
		// If offset > 0, we're loading more messages - use fromMessageId for pagination
		// This is more reliable than using offset alone, especially when filtering for media
		s.lastMessageMu.RLock()
		lastID, exists := s.lastMessageIDs[chatID]
		s.lastMessageMu.RUnlock()

		if exists && lastID > 0 {
			fromMessageID = lastID
			offset = 0 // Use 0 offset when using fromMessageId (valid: non-positive)
		} else {
			// Fallback: convert to negative offset (less reliable)
			// This happens if we don't have a cached message ID yet
			// TDLib requires non-positive offset when fromMessageId is 0
			offset = -offset
		}
	} else if offset < 0 {
		// offset is already negative, which is valid for TDLib
		// fromMessageID remains 0
	}

	// GetChatHistory now automatically handles reactions errors and offset errors with fallback
	// For initial loads (offset=0), retry a few times in case TDLib needs time to initialize
	var messages *client.Messages
	maxRetries := 3
	if offset == 0 && fromMessageID == 0 {
		// Initial load - retry with exponential backoff
		for attempt := 0; attempt < maxRetries; attempt++ {
			messages, err = s.telegramClient.GetChatHistory(context.Background(), chatID, fromMessageID, offset, limit)
			if err == nil && len(messages.Messages) > 0 {
				// Success - break out of retry loop
				break
			}

			if err == nil && len(messages.Messages) == 0 && attempt < maxRetries-1 {
				// Got empty result, wait and retry
				log.Printf("Empty result on initial load for chat %d, retrying (attempt %d/%d)", chatID, attempt+1, maxRetries)
				time.Sleep(time.Duration(attempt+1) * 200 * time.Millisecond)
				continue
			}

			if err != nil {
				// Check if it's a retryable error
				errMsg := strings.ToLower(err.Error())
				isRetryable := strings.Contains(errMsg, "timeout") ||
					strings.Contains(errMsg, "not ready") ||
					strings.Contains(errMsg, "not initialized")

				if isRetryable && attempt < maxRetries-1 {
					log.Printf("Retryable error on initial load for chat %d, retrying (attempt %d/%d): %v", chatID, attempt+1, maxRetries, err)
					time.Sleep(time.Duration(attempt+1) * 200 * time.Millisecond)
					continue
				}
			}

			// If we get here, either we've exhausted retries or it's a non-retryable error
			break
		}
	} else {
		// Not initial load - single attempt
		messages, err = s.telegramClient.GetChatHistory(context.Background(), chatID, fromMessageID, offset, limit)
	}

	if err != nil {
		// Log the error for debugging
		log.Printf("Error getting chat history for chat %d (offset=%d, fromMessageID=%d): %v", chatID, offset, fromMessageID, err)

		// If it's still a reactions error after fallback attempts, return user-friendly error
		if isReactionsUnmarshalError(err) {
			s.sendError(w, http.StatusInternalServerError, "Failed to get messages due to TDLib version mismatch with reactions field. Multiple recovery attempts failed. This chat contains messages with reactions that are incompatible with the current TDLib client version.")
			return
		}

		// Check for offset parameter errors - these should be handled in GetChatHistoryWithReactionsFallback
		// If we still get one here, try a final retry with offset=-1
		errMsg := strings.ToLower(err.Error())
		if strings.Contains(errMsg, "offset must be non-positive") {
			log.Printf("Offset error still present after fallback, retrying with offset=-1 (chatID=%d, fromMessageID=%d, offset=%d)", chatID, fromMessageID, offset)
			// Final retry with offset=-1 and fromMessageID=0 (strictly negative offset)
			retryMessages, retryErr := s.telegramClient.GetChatHistory(context.Background(), chatID, 0, -1, limit)
			if retryErr == nil {
				log.Printf("Final retry with offset=-1 succeeded")
				messages = retryMessages
				err = nil
			} else {
				s.sendError(w, http.StatusBadRequest, "Invalid offset parameter. Offset must be non-positive when getting chat history.")
				return
			}
		}

		// If error still exists after all retries, return it
		if err != nil {
			// Generic error response
			s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get messages: %v", err))
			return
		}
	}

	// If we got no messages, return empty array (don't error)
	// Log this case for debugging initial load issues
	if len(messages.Messages) == 0 {
		log.Printf("No messages returned for chat %d (offset=%d, fromMessageID=%d)", chatID, offset, fromMessageID)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]MessageResponse{})
		return
	}

	messageResponses := make([]MessageResponse, 0, len(messages.Messages))
	for _, msg := range messages.Messages {
		msgResp := MessageResponse{
			ID:      msg.Id,
			ChatID:  chatID,
			Date:    int64(msg.Date),
			HasFile: s.messageHasFile(msg),
		}

		if textMsg, ok := msg.Content.(*client.MessageText); ok {
			msgResp.Text = textMsg.Text.Text
		}

		// Get file details if available
		file, err := s.telegramClient.GetMessageFile(context.Background(), msg)
		if err == nil {
			msgResp.FileID = file.Id
			msgResp.FileSize = file.ExpectedSize
			msgResp.MediaType = s.getMessageMediaType(msg)
			msgResp.FileName = s.extractFileName(msg)
		}

		// Get thumbnail file ID if available
		msgResp.ThumbnailFileID = s.getMessageThumbnailFileID(msg)

		messageResponses = append(messageResponses, msgResp)
	}

	// Store the oldest message ID for pagination (last in the slice, as messages are ordered newest first)
	if len(messages.Messages) > 0 {
		oldestMessageID := messages.Messages[len(messages.Messages)-1].Id
		s.lastMessageMu.Lock()
		s.lastMessageIDs[chatID] = oldestMessageID
		s.lastMessageMu.Unlock()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(messageResponses)
}

func (s *Server) handleSearchChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Extract chat ID from path
	path := r.URL.Path
	chatID, err := s.extractChatID(path)
	if err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid chat ID: %v", err))
		return
	}

	// Get query parameter
	query := r.URL.Query().Get("query")
	if query == "" {
		s.sendError(w, http.StatusBadRequest, "query parameter is required")
		return
	}

	// Get limit parameter (default: 50)
	limit := int32(50)
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.ParseInt(limitStr, 10, 32); err == nil && l > 0 && l <= 100 {
			limit = int32(l)
		}
	}

	// Use fallback method directly due to TDLib version mismatch with SearchChatMessages
	// The SearchChatMessages method fails to unmarshal reactions field correctly
	// Fallback uses GetChatHistory and filters locally, which is more reliable
	s.handleSearchChatMessagesFallback(w, chatID, query, limit)
}

func (s *Server) handleSearchChatMessagesFallback(w http.ResponseWriter, chatID int64, query string, limit int32) {
	// Fallback: Get recent messages and filter locally
	// This is less efficient but works when SearchChatMessages has version issues
	searchLimit := limit * 10 // Get more messages to increase chance of finding matches

	messages, err := s.telegramClient.GetChatHistory(context.Background(), chatID, 0, 0, searchLimit)
	if err != nil {
		// Check if this is a known TDLib version mismatch issue with reactions
		if isReactionsUnmarshalError(err) {
			s.sendError(w, http.StatusInternalServerError, "Failed to search messages due to TDLib version mismatch with reactions field. This chat contains messages with reactions that are incompatible with the current TDLib client version.")
			return
		}
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get chat history: %v", err))
		return
	}

	// Filter messages locally by query string (case-insensitive)
	queryLower := strings.ToLower(query)
	messageResponses := make([]MessageResponse, 0, limit)

	for _, msg := range messages.Messages {
		// Check if message text contains the query
		matches := false
		var textContent string

		if textMsg, ok := msg.Content.(*client.MessageText); ok {
			textContent = textMsg.Text.Text
			if strings.Contains(strings.ToLower(textContent), queryLower) {
				matches = true
			}
		}

		// Also check caption for media messages
		if !matches {
			switch content := msg.Content.(type) {
			case *client.MessagePhoto:
				if content.Caption != nil && strings.Contains(strings.ToLower(content.Caption.Text), queryLower) {
					matches = true
					textContent = content.Caption.Text
				}
			case *client.MessageVideo:
				if content.Caption != nil && strings.Contains(strings.ToLower(content.Caption.Text), queryLower) {
					matches = true
					textContent = content.Caption.Text
				}
			case *client.MessageDocument:
				if content.Caption != nil && strings.Contains(strings.ToLower(content.Caption.Text), queryLower) {
					matches = true
					textContent = content.Caption.Text
				}
			case *client.MessageAnimation:
				if content.Caption != nil && strings.Contains(strings.ToLower(content.Caption.Text), queryLower) {
					matches = true
					textContent = content.Caption.Text
				}
			}
		}

		if matches {
			msgResp := MessageResponse{
				ID:      msg.Id,
				ChatID:  chatID,
				Date:    int64(msg.Date),
				HasFile: s.messageHasFile(msg),
				Text:    textContent,
			}
			// Get thumbnail file ID if available
			msgResp.ThumbnailFileID = s.getMessageThumbnailFileID(msg)
			messageResponses = append(messageResponses, msgResp)

			if int32(len(messageResponses)) >= limit {
				break
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(messageResponses)
}

func (s *Server) handleSearchChatMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Extract chat ID from path
	path := r.URL.Path
	chatID, err := s.extractChatID(path)
	if err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid chat ID: %v", err))
		return
	}

	// Get optional media type filter
	mediaTypeFilter := r.URL.Query().Get("type")
	validMediaTypes := map[string]bool{
		"photo":      true,
		"video":      true,
		"document":   true,
		"audio":      true,
		"voice":      true,
		"video_note": true,
		"animation":  true,
		"sticker":    true,
	}
	if mediaTypeFilter != "" && !validMediaTypes[mediaTypeFilter] {
		s.sendError(w, http.StatusBadRequest, "Invalid media type. Valid types: photo, video, document, audio, voice, video_note, animation, sticker")
		return
	}

	// Get optional query parameter for caption search
	query := r.URL.Query().Get("query")
	queryLower := ""
	if query != "" {
		queryLower = strings.ToLower(query)
	}

	// Get limit parameter (default: 50)
	limit := int32(50)
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.ParseInt(limitStr, 10, 32); err == nil && l > 0 && l <= 100 {
			limit = int32(l)
		}
	}

	// Get offset parameter (default: 0)
	offset := int32(0)
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if o, err := strconv.ParseInt(offsetStr, 10, 32); err == nil {
			offset = int32(o)
			// TDLib requires offset to be non-positive when fromMessageId is 0
			// Convert positive offset to negative
			if offset > 0 {
				offset = -offset
			}
		}
	}

	// Get more messages to increase chance of finding matches
	// If searching by caption, we need more messages
	searchLimit := limit * 10
	if query != "" {
		searchLimit = limit * 20 // Need more messages when filtering by caption
	}

	messages, err := s.telegramClient.GetChatHistory(context.Background(), chatID, 0, offset, searchLimit)
	if err != nil {
		// Check if this is a known TDLib version mismatch issue with reactions
		if isReactionsUnmarshalError(err) {
			s.sendError(w, http.StatusInternalServerError, "Failed to get media messages due to TDLib version mismatch with reactions field. This chat contains messages with reactions that are incompatible with the current TDLib client version.")
			return
		}
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get chat history: %v", err))
		return
	}

	// Filter messages for media content
	messageResponses := make([]MessageResponse, 0, limit)
	for _, msg := range messages.Messages {
		mediaType := s.getMessageMediaType(msg)
		if mediaType == "" {
			continue // Skip non-media messages
		}

		// Filter by media type if specified
		if mediaTypeFilter != "" && mediaType != mediaTypeFilter {
			continue
		}

		// If query is provided, check caption
		if query != "" {
			caption := s.getMessageCaption(msg)
			if caption == "" || !strings.Contains(strings.ToLower(caption), queryLower) {
				continue
			}
		}

		msgResp := MessageResponse{
			ID:        msg.Id,
			ChatID:    chatID,
			Date:      int64(msg.Date),
			HasFile:   s.messageHasFile(msg),
			MediaType: mediaType,
		}

		// Add caption if available
		if caption := s.getMessageCaption(msg); caption != "" {
			msgResp.Text = caption
		}

		// Get file details if available
		file, err := s.telegramClient.GetMessageFile(context.Background(), msg)
		if err == nil {
			msgResp.FileID = file.Id
			msgResp.FileSize = file.ExpectedSize
			msgResp.FileName = s.extractFileName(msg)
		}

		// Get thumbnail file ID if available
		msgResp.ThumbnailFileID = s.getMessageThumbnailFileID(msg)

		messageResponses = append(messageResponses, msgResp)

		if int32(len(messageResponses)) >= limit {
			break
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(messageResponses)
}

func (s *Server) handleMessageRoutes(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if hasSuffix(path, "/download") {
		s.handleDownloadMessage(w, r)
	} else if hasSuffix(path, "/info") {
		s.handleGetMessageInfo(w, r)
	} else {
		http.NotFound(w, r)
	}
}

func (s *Server) handleDownloadMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	chatID, messageID, err := s.extractChatAndMessageID(r.URL.Path)
	if err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid IDs: %v", err))
		return
	}

	taskID, err := s.downloader.DownloadMessage(context.Background(), chatID, messageID)
	if err != nil {
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to start download: %v", err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"task_id": taskID})
}

func (s *Server) handleGetMessageInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	chatID, messageID, err := s.extractChatAndMessageID(r.URL.Path)
	if err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid IDs: %v", err))
		return
	}

	message, err := s.telegramClient.GetMessage(context.Background(), chatID, messageID)
	if err != nil {
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get message: %v", err))
		return
	}

	msgResp := MessageResponse{
		ID:      message.Id,
		ChatID:  chatID,
		Date:    int64(message.Date),
		HasFile: s.messageHasFile(message),
	}

	// Get file details if available
	file, err := s.telegramClient.GetMessageFile(context.Background(), message)
	if err == nil {
		msgResp.FileID = file.Id
		msgResp.FileSize = file.ExpectedSize
		msgResp.MediaType = s.getMessageMediaType(message)

		// Extract filename from message content
		msgResp.FileName = s.extractFileName(message)
	}

	// Get thumbnail file ID if available
	msgResp.ThumbnailFileID = s.getMessageThumbnailFileID(message)

	// Get text content
	if textMsg, ok := message.Content.(*client.MessageText); ok {
		msgResp.Text = textMsg.Text.Text
	} else {
		msgResp.Text = s.getMessageCaption(message)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(msgResp)
}

func (s *Server) handleBatchDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		MessageIDs []struct {
			ChatID    int64 `json:"chat_id"`
			MessageID int64 `json:"message_id"`
		} `json:"message_ids"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request body: %v", err))
		return
	}

	taskIDs := make([]string, 0, len(req.MessageIDs))
	for _, msg := range req.MessageIDs {
		taskID, err := s.downloader.DownloadMessage(context.Background(), msg.ChatID, msg.MessageID)
		if err != nil {
			log.Printf("Failed to start download for message %d in chat %d: %v", msg.MessageID, msg.ChatID, err)
			continue
		}
		taskIDs = append(taskIDs, taskID)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"task_ids": taskIDs,
		"count":    len(taskIDs),
	})
}

func (s *Server) handleDownloadChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Check if path ends with /download
	path := r.URL.Path
	if !hasSuffix(path, "/download") {
		return
	}

	chatID, err := s.extractChatID(path)
	if err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid chat ID: %v", err))
		return
	}

	limit := int32(1000)
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.ParseInt(limitStr, 10, 32); err == nil {
			limit = int32(l)
		}
	}

	go func() {
		if err := s.downloader.DownloadChatHistory(context.Background(), chatID, limit); err != nil {
			log.Printf("Error downloading chat history: %v", err)
		}
	}()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "started"})
}

func (s *Server) handleGetDownloads(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tasks := s.downloader.GetAllTasks()
	taskResponses := make([]DownloadTaskResponse, 0, len(tasks))
	for _, task := range tasks {
		taskResponses = append(taskResponses, s.taskToResponse(task))
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(taskResponses)
}

func (s *Server) handleGetDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	taskID := r.URL.Path[len("/api/downloads/"):]
	task, exists := s.downloader.GetTask(taskID)
	if !exists {
		s.sendError(w, http.StatusNotFound, "Download task not found")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.taskToResponse(task))
}

func (s *Server) taskToResponse(task *downloader.DownloadTask) DownloadTaskResponse {
	return DownloadTaskResponse{
		ID:          task.ID,
		ChatID:      task.ChatID,
		MessageID:   task.MessageID,
		FileID:      task.FileID,
		FileName:    task.FileName,
		FilePath:    task.FilePath,
		Status:      string(task.Status),
		Progress:    task.Progress,
		Error:       task.Error,
		StartedAt:   task.StartedAt,
		CompletedAt: task.CompletedAt,
	}
}

func (s *Server) handleFileRoutes(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	// Format: /api/files/{fileId}/thumbnail
	if hasSuffix(path, "/thumbnail") {
		s.handleThumbnailFile(w, r)
	} else {
		http.NotFound(w, r)
	}
}

func (s *Server) handleThumbnailFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Extract file ID from path: /api/files/{fileId}/thumbnail
	path := r.URL.Path
	parts := splitPath(path)
	if len(parts) < 4 || parts[0] != "api" || parts[1] != "files" || parts[3] != "thumbnail" {
		s.sendError(w, http.StatusBadRequest, "Invalid path format. Expected: /api/files/{fileId}/thumbnail")
		return
	}

	fileID, err := strconv.ParseInt(parts[2], 10, 32)
	if err != nil {
		s.sendError(w, http.StatusBadRequest, fmt.Sprintf("Invalid file ID: %v", err))
		return
	}

	// Get file info
	file, err := s.telegramClient.GetFile(context.Background(), int32(fileID))
	if err != nil {
		s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to get file: %v", err))
		return
	}

	// If file is not downloaded, start download
	if !file.Local.IsDownloadingCompleted {
		_, err = s.telegramClient.DownloadFile(context.Background(), int32(fileID), 1)
		if err != nil {
			s.sendError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to start download: %v", err))
			return
		}

		// Wait for download to complete (with timeout)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				s.sendError(w, http.StatusRequestTimeout, "Thumbnail download timeout")
				return
			case <-ticker.C:
				updatedFile, err := s.telegramClient.GetFile(context.Background(), int32(fileID))
				if err == nil && updatedFile.Local.IsDownloadingCompleted {
					file = updatedFile
					goto serveFile
				}
			}
		}
	}

serveFile:
	// Serve the file
	if file.Local.Path == "" {
		s.sendError(w, http.StatusNotFound, "File not found")
		return
	}

	// Set appropriate content type
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, file.Local.Path)
}

func (s *Server) messageHasFile(msg *client.Message) bool {
	_, err := s.telegramClient.GetMessageFile(context.Background(), msg)
	return err == nil
}

// getMessageMediaType returns the media type of a message, or empty string if not a media message
func (s *Server) getMessageMediaType(msg *client.Message) string {
	switch msg.Content.(type) {
	case *client.MessagePhoto:
		return "photo"
	case *client.MessageVideo:
		return "video"
	case *client.MessageDocument:
		return "document"
	case *client.MessageAudio:
		return "audio"
	case *client.MessageVoiceNote:
		return "voice"
	case *client.MessageVideoNote:
		return "video_note"
	case *client.MessageAnimation:
		return "animation"
	case *client.MessageSticker:
		return "sticker"
	default:
		return ""
	}
}

// getMessageCaption extracts the caption from a media message
func (s *Server) getMessageCaption(msg *client.Message) string {
	switch content := msg.Content.(type) {
	case *client.MessagePhoto:
		if content.Caption != nil {
			return content.Caption.Text
		}
	case *client.MessageVideo:
		if content.Caption != nil {
			return content.Caption.Text
		}
	case *client.MessageDocument:
		if content.Caption != nil {
			return content.Caption.Text
		}
	case *client.MessageAnimation:
		if content.Caption != nil {
			return content.Caption.Text
		}
	case *client.MessageAudio:
		if content.Caption != nil {
			return content.Caption.Text
		}
	case *client.MessageVoiceNote:
		if content.Caption != nil {
			return content.Caption.Text
		}
	}
	return ""
}

// extractFileName extracts the filename from a message
func (s *Server) extractFileName(msg *client.Message) string {
	switch content := msg.Content.(type) {
	case *client.MessageDocument:
		return content.Document.FileName
	case *client.MessageVideo:
		if content.Video.FileName != "" {
			return content.Video.FileName
		}
		return "video.mp4"
	case *client.MessageAudio:
		if content.Audio.FileName != "" {
			return content.Audio.FileName
		}
		return "audio.mp3"
	case *client.MessagePhoto:
		return "photo.jpg"
	case *client.MessageVoiceNote:
		return "voice.ogg"
	case *client.MessageVideoNote:
		return "video_note.mp4"
	case *client.MessageAnimation:
		return "animation.gif"
	case *client.MessageSticker:
		return "sticker.webp"
	}
	return ""
}

// getMessageThumbnailFileID extracts the thumbnail file ID from a message
// Returns 0 if no thumbnail is available
func (s *Server) getMessageThumbnailFileID(msg *client.Message) int32 {
	switch content := msg.Content.(type) {
	case *client.MessagePhoto:
		// For photos, use a medium-sized version as thumbnail (not the largest)
		if len(content.Photo.Sizes) > 0 {
			// Use a medium size if available, otherwise smallest
			// Sizes are typically ordered from smallest to largest
			idx := len(content.Photo.Sizes) / 2
			if idx >= len(content.Photo.Sizes) {
				idx = len(content.Photo.Sizes) - 1
			}
			if idx < 0 {
				idx = 0
			}
			return content.Photo.Sizes[idx].Photo.Id
		}
	case *client.MessageVideo:
		if content.Video.Thumbnail != nil {
			return content.Video.Thumbnail.File.Id
		}
	case *client.MessageAnimation:
		if content.Animation.Thumbnail != nil {
			return content.Animation.Thumbnail.File.Id
		}
	case *client.MessageDocument:
		if content.Document.Thumbnail != nil {
			return content.Document.Thumbnail.File.Id
		}
	case *client.MessageSticker:
		if content.Sticker.Thumbnail != nil {
			return content.Sticker.Thumbnail.File.Id
		}
	}
	return 0
}

func (s *Server) extractChatID(path string) (int64, error) {
	// Simple extraction - in production, use a proper router
	// Format: /api/chats/{chatId} or /api/chats/{chatId}/...
	parts := splitPath(path)
	for i, part := range parts {
		if part == "chats" && i+1 < len(parts) {
			return strconv.ParseInt(parts[i+1], 10, 64)
		}
	}
	return 0, fmt.Errorf("chat ID not found in path")
}

func (s *Server) extractChatAndMessageID(path string) (int64, int64, error) {
	// Format: /api/messages/{chatId}/{messageId}/download
	parts := splitPath(path)
	for i, part := range parts {
		if part == "messages" && i+2 < len(parts) {
			chatID, err1 := strconv.ParseInt(parts[i+1], 10, 64)
			messageID, err2 := strconv.ParseInt(parts[i+2], 10, 64)
			if err1 != nil || err2 != nil {
				return 0, 0, fmt.Errorf("invalid IDs")
			}
			return chatID, messageID, nil
		}
	}
	return 0, 0, fmt.Errorf("IDs not found in path")
}

func splitPath(path string) []string {
	parts := []string{}
	current := ""
	for _, char := range path {
		if char == '/' {
			if current != "" {
				parts = append(parts, current)
				current = ""
			}
		} else {
			current += string(char)
		}
	}
	if current != "" {
		parts = append(parts, current)
	}
	return parts
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > len(substr) && (s[:len(substr)] == substr || s[len(s)-len(substr):] == substr ||
			indexOf(s, substr) >= 0)))
}

func indexOf(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

func hasSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}

func getChatTypeString(chatType client.ChatType) string {
	switch chatType.(type) {
	case *client.ChatTypePrivate:
		return "private"
	case *client.ChatTypeBasicGroup:
		return "basic_group"
	case *client.ChatTypeSupergroup:
		return "supergroup"
	case *client.ChatTypeSecret:
		return "secret"
	default:
		return "unknown"
	}
}

func (s *Server) chatToResponse(chat *client.Chat) ChatResponse {
	chatResp := ChatResponse{
		ID:    chat.Id,
		Title: chat.Title,
		Type:  getChatTypeString(chat.Type),
	}

	// Extract username and additional info based on chat type
	switch chatType := chat.Type.(type) {
	case *client.ChatTypeSupergroup:
		// Try to get supergroup info for username and member count
		if chatType.SupergroupId != 0 {
			supergroup, err := s.telegramClient.GetClient().GetSupergroup(&client.GetSupergroupRequest{
				SupergroupId: chatType.SupergroupId,
			})
			if err == nil {
				if supergroup.Usernames != nil && len(supergroup.Usernames.ActiveUsernames) > 0 {
					chatResp.Username = supergroup.Usernames.ActiveUsernames[0]
				}
				if supergroup.MemberCount > 0 {
					chatResp.MemberCount = supergroup.MemberCount
				}
			}
		}
	case *client.ChatTypeBasicGroup:
		// Try to get basic group info for member count
		if chatType.BasicGroupId != 0 {
			basicGroup, err := s.telegramClient.GetClient().GetBasicGroup(&client.GetBasicGroupRequest{
				BasicGroupId: chatType.BasicGroupId,
			})
			if err == nil && basicGroup.MemberCount > 0 {
				chatResp.MemberCount = basicGroup.MemberCount
			}
		}
	case *client.ChatTypePrivate:
		// Try to get user info for username
		if chatType.UserId != 0 {
			user, err := s.telegramClient.GetClient().GetUser(&client.GetUserRequest{
				UserId: chatType.UserId,
			})
			if err == nil {
				if user.Usernames != nil && len(user.Usernames.ActiveUsernames) > 0 {
					chatResp.Username = user.Usernames.ActiveUsernames[0]
				}
			}
		}
	}

	return chatResp
}

// isReactionsUnmarshalError checks if an error is related to reactions/interaction_info unmarshaling
// This is a known issue with TDLib version mismatches where the reactions field format
// is incompatible with the go-tdlib client library
func isReactionsUnmarshalError(err error) bool {
	if err == nil {
		return false
	}

	errMsg := strings.ToLower(err.Error())

	// Check for JSON unmarshal errors related to reactions
	hasUnmarshal := strings.Contains(errMsg, "cannot unmarshal") ||
		strings.Contains(errMsg, "unmarshal")
	hasReactions := strings.Contains(errMsg, "reactions") ||
		strings.Contains(errMsg, "interaction_info")
	hasMessagesField := strings.Contains(errMsg, "messages.messages") ||
		strings.Contains(errMsg, "message.reaction")

	// Check for json.UnmarshalTypeError or json.SyntaxError
	var jsonErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	if errors.As(err, &jsonErr) {
		// Check if it's related to reactions field
		if strings.Contains(strings.ToLower(jsonErr.Field), "reaction") ||
			strings.Contains(strings.ToLower(jsonErr.Field), "interaction") {
			return true
		}
	}
	if errors.As(err, &syntaxErr) {
		// Syntax errors might also indicate version mismatch
		if hasReactions {
			return true
		}
	}

	// Pattern matching for the specific error
	return hasUnmarshal && (hasReactions || hasMessagesField)
}

func (s *Server) sendError(w http.ResponseWriter, code int, message string) {
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(ErrorResponse{Error: message})
}
