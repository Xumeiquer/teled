package telegram

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Xumeiquer/teled/internal/config"
	"github.com/zelenin/go-tdlib/client"
)

type Client struct {
	tdlibClient *client.Client
	config      *config.Config
	authorizer  client.AuthorizationStateHandler
}

func NewClient(cfg *config.Config) (*Client, error) {
	tdlibParameters := &client.SetTdlibParametersRequest{
		UseTestDc:           cfg.UseTestDC,
		DatabaseDirectory:   cfg.DatabaseDir,
		FilesDirectory:      cfg.FilesDir,
		UseFileDatabase:     true,
		UseChatInfoDatabase: true,
		UseMessageDatabase:  true,
		UseSecretChats:      false,
		ApiId:               cfg.APIID,
		ApiHash:             cfg.APIHash,
		SystemLanguageCode:  "en",
		DeviceModel:         "Server",
		SystemVersion:       "1.0.0",
		ApplicationVersion:  "1.0.0",
	}

	var authorizer client.AuthorizationStateHandler

	// Set log verbosity before creating client
	_, err := client.SetLogVerbosityLevel(&client.SetLogVerbosityLevelRequest{
		NewVerbosityLevel: int32(cfg.LogLevel),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set log verbosity: %w", err)
	}

	if cfg.BotToken != "" {
		// Bot authorizer
		authorizer = client.BotAuthorizer(cfg.BotToken)
		log.Println("Using bot token authentication")
	} else {
		// Client authorizer (requires manual interaction)
		clientAuth := client.ClientAuthorizer()
		authorizer = clientAuth

		// Send TDLib parameters to the authorizer channel
		// This is required before the client starts authorization
		clientAuth.TdlibParameters <- tdlibParameters

		// Start the CLI interactor BEFORE creating the client
		// This ensures it's ready to receive authorization states
		// CliInteractor must run in a goroutine and needs stdin access
		go client.CliInteractor(clientAuth)

		// Give the goroutine a moment to start
		time.Sleep(100 * time.Millisecond)

		log.Println("Using client authentication (interactive)")
		log.Println("Authorization prompts will appear in this terminal.")
		log.Println("Waiting for authorization to begin...")
	}

	// Create the client with the authorizer
	// NewClient will automatically call Authorize internally, which will:
	// 1. Get authorization states
	// 2. Call authorizer.Handle() for each state
	// 3. Handle() sends states to the State channel
	// 4. CliInteractor reads from State channel and prompts user
	// Note: NewClient blocks until authorization is complete
	tdlibClient, err := client.NewClient(authorizer)
	if err != nil {
		return nil, fmt.Errorf("failed to create TDLib client: %w", err)
	}

	// Verify TDLib version
	versionOption, err := client.GetOption(&client.GetOptionRequest{
		Name: "version",
	})
	if err == nil {
		commitOption, err := client.GetOption(&client.GetOptionRequest{
			Name: "commit_hash",
		})
		if err == nil {
			log.Printf("TDLib version: %s (commit: %s)",
				versionOption.(*client.OptionValueString).Value,
				commitOption.(*client.OptionValueString).Value)
		}
	}

	return &Client{
		tdlibClient: tdlibClient,
		config:      cfg,
		authorizer:  authorizer,
	}, nil
}

func (c *Client) GetMe(ctx context.Context) (*client.User, error) {
	return c.tdlibClient.GetMe()
}

func (c *Client) GetChats(ctx context.Context, limit int32) ([]int64, error) {
	req := &client.GetChatsRequest{
		Limit: limit,
	}
	chats, err := c.tdlibClient.GetChats(req)
	if err != nil {
		return nil, err
	}
	return chats.ChatIds, nil
}

// GetAllChats fetches all available chats by iteratively loading and retrieving them
// This uses a two-phase approach: load chats into cache, then retrieve them
func (c *Client) GetAllChats(ctx context.Context) ([]int64, error) {
	batchSize := int32(1000)

	log.Printf("Loading all chats from TDLib...")

	// Phase 1: Load all chats using LoadChats until we get a 404 (all chats loaded)
	// LoadChats loads chats into TDLib's cache
	loadCount := 0
	maxLoadAttempts := 10000 // Safety limit
	consecutiveNoNewChats := 0
	lastChatCount := 0

	for loadCount < maxLoadAttempts {
		loadReq := &client.LoadChatsRequest{
			ChatList: nil, // nil means main chat list
			Limit:    batchSize,
		}

		_, err := c.tdlibClient.LoadChats(loadReq)
		if err != nil {
			// 404 error means all chats have been loaded
			errMsg := strings.ToLower(err.Error())
			if strings.Contains(errMsg, "404") || strings.Contains(errMsg, "not found") ||
				strings.Contains(errMsg, "all chats have been loaded") {
				log.Printf("All chats loaded (after %d LoadChats calls)", loadCount)
				break
			}
			// Other errors should be returned
			return nil, fmt.Errorf("failed to load chats: %w", err)
		}

		loadCount++

		// After loading, check how many chats we can retrieve
		// This helps us detect when we've loaded everything
		getReq := &client.GetChatsRequest{
			ChatList: nil,
			Limit:    100000, // Use high limit to check total
		}

		chats, err := c.tdlibClient.GetChats(getReq)
		if err != nil {
			log.Printf("Warning: Failed to get chats during loading: %v", err)
			// Continue loading even if GetChats fails
			time.Sleep(10 * time.Millisecond)
			continue
		}

		currentChatCount := len(chats.ChatIds)

		// If the chat count hasn't increased, we might have loaded everything
		if currentChatCount == lastChatCount {
			consecutiveNoNewChats++
			// If we've had 3 consecutive loads with no new chats, we're done
			if consecutiveNoNewChats >= 3 {
				log.Printf("No new chats after %d consecutive loads, assuming all chats loaded", consecutiveNoNewChats)
				break
			}
		} else {
			consecutiveNoNewChats = 0
			lastChatCount = currentChatCount
		}

		// Log progress every 10 loads
		if loadCount%10 == 0 {
			log.Printf("Loaded %d batches, retrieved %d chats so far", loadCount, currentChatCount)
		}

		// Small delay to allow TDLib to process the load
		time.Sleep(10 * time.Millisecond)
	}

	if loadCount >= maxLoadAttempts {
		log.Printf("Warning: Reached maximum load attempts (%d), proceeding with retrieval", maxLoadAttempts)
	}

	// Phase 2: Retrieve all loaded chats with GetChats using the highest limit
	// Try progressively higher limits to find TDLib's maximum
	log.Printf("Retrieving all loaded chats...")

	limits := []int32{10000, 50000, 100000, 200000}
	var finalChatIDs []int64
	maxRetrieved := 0

	for _, limit := range limits {
		getReq := &client.GetChatsRequest{
			ChatList: nil,
			Limit:    limit,
		}

		chats, err := c.tdlibClient.GetChats(getReq)
		if err != nil {
			log.Printf("Warning: Failed to get chats with limit %d: %v", limit, err)
			continue
		}

		retrievedCount := len(chats.ChatIds)
		log.Printf("Retrieved %d chats with limit %d", retrievedCount, limit)

		// Keep track of the maximum we've retrieved
		if retrievedCount > maxRetrieved {
			maxRetrieved = retrievedCount
			finalChatIDs = chats.ChatIds
		}

		// If we got fewer chats than the limit, we likely have all chats
		if retrievedCount < int(limit) {
			log.Printf("Got fewer chats than limit (%d < %d), all chats retrieved", retrievedCount, limit)
			break
		}

		// If we got exactly the limit and it's the last limit, use it
		if retrievedCount == int(limit) && limit == limits[len(limits)-1] {
			log.Printf("Got exactly the maximum limit (%d), this might be TDLib's maximum", limit)
			break
		}
	}

	// Remove duplicates (shouldn't be any, but be safe)
	uniqueMap := make(map[int64]bool)
	result := make([]int64, 0, len(finalChatIDs))
	for _, chatID := range finalChatIDs {
		if !uniqueMap[chatID] {
			uniqueMap[chatID] = true
			result = append(result, chatID)
		}
	}

	log.Printf("Retrieved %d unique chats total", len(result))
	return result, nil
}

func (c *Client) GetChat(ctx context.Context, chatID int64) (*client.Chat, error) {
	chat, err := c.tdlibClient.GetChat(&client.GetChatRequest{
		ChatId: chatID,
	})
	if err != nil {
		// Check if this is a known TDLib version mismatch issue with reactions field
		errMsg := err.Error()
		if strings.Contains(errMsg, "reactions") || strings.Contains(errMsg, "interaction_info") {
			// This is a known issue - return a wrapped error that can be handled gracefully
			return nil, fmt.Errorf("TDLIB_VERSION_MISMATCH: %w", err)
		}
		return nil, err
	}
	return chat, nil
}

func (c *Client) GetChatHistory(ctx context.Context, chatID int64, fromMessageID int64, offset int32, limit int32) (*client.Messages, error) {
	// Use the fallback method that handles reactions errors automatically
	return c.GetChatHistoryWithReactionsFallback(ctx, chatID, fromMessageID, offset, limit)
}

// GetChatHistoryLocal gets chat history using only locally cached messages
// This can be used as a fallback when server-side requests fail due to version mismatches
func (c *Client) GetChatHistoryLocal(ctx context.Context, chatID int64, fromMessageID int64, offset int32, limit int32) (*client.Messages, error) {
	return c.tdlibClient.GetChatHistory(&client.GetChatHistoryRequest{
		ChatId:        chatID,
		FromMessageId: fromMessageID,
		Offset:        offset,
		Limit:         limit,
		OnlyLocal:     true,
	})
}

func (c *Client) SearchChatMessages(ctx context.Context, chatID int64, query string, limit int32) (*client.FoundChatMessages, error) {
	return c.tdlibClient.SearchChatMessages(&client.SearchChatMessagesRequest{
		ChatId:        chatID,
		Query:         query,
		Limit:         limit,
		FromMessageId: 0,
		Offset:        0,
	})
}

func (c *Client) SearchPublicChats(ctx context.Context, query string) (*client.Chats, error) {
	return c.tdlibClient.SearchPublicChats(&client.SearchPublicChatsRequest{
		Query: query,
	})
}

func (c *Client) DownloadFile(ctx context.Context, fileID int32, priority int32) (*client.File, error) {
	req := &client.DownloadFileRequest{
		FileId:      fileID,
		Priority:    priority,
		Synchronous: false,
	}
	return c.tdlibClient.DownloadFile(req)
}

func (c *Client) GetFile(ctx context.Context, fileID int32) (*client.File, error) {
	return c.tdlibClient.GetFile(&client.GetFileRequest{
		FileId: fileID,
	})
}

func (c *Client) GetRemoteFile(ctx context.Context, remoteFileID string, fileType client.FileType) (*client.File, error) {
	return c.tdlibClient.GetRemoteFile(&client.GetRemoteFileRequest{
		RemoteFileId: remoteFileID,
		FileType:     fileType,
	})
}

func (c *Client) GetMessage(ctx context.Context, chatID int64, messageID int64) (*client.Message, error) {
	return c.tdlibClient.GetMessage(&client.GetMessageRequest{
		ChatId:    chatID,
		MessageId: messageID,
	})
}

func (c *Client) GetMessageFile(ctx context.Context, message *client.Message) (*client.File, error) {
	content := message.Content
	var fileID int32

	switch contentType := content.(type) {
	case *client.MessagePhoto:
		if len(contentType.Photo.Sizes) > 0 {
			// Get the largest size
			largest := contentType.Photo.Sizes[len(contentType.Photo.Sizes)-1]
			fileID = largest.Photo.Id
		}
	case *client.MessageDocument:
		fileID = contentType.Document.Document.Id
	case *client.MessageVideo:
		fileID = contentType.Video.Video.Id
	case *client.MessageAudio:
		fileID = contentType.Audio.Audio.Id
	case *client.MessageVoiceNote:
		fileID = contentType.VoiceNote.Voice.Id
	case *client.MessageVideoNote:
		fileID = contentType.VideoNote.Video.Id
	case *client.MessageAnimation:
		fileID = contentType.Animation.Animation.Id
	case *client.MessageSticker:
		fileID = contentType.Sticker.Sticker.Id
	default:
		return nil, fmt.Errorf("message does not contain a downloadable file")
	}

	if fileID == 0 {
		return nil, fmt.Errorf("no file ID found in message")
	}

	return c.GetFile(ctx, fileID)
}

func (c *Client) Close(ctx context.Context) error {
	_, err := c.tdlibClient.Close()
	return err
}

func (c *Client) GetClient() *client.Client {
	return c.tdlibClient
}
