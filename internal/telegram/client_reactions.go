package telegram

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/zelenin/go-tdlib/client"
)

// GetChatHistoryWithReactionsFallback gets chat history with automatic fallback
// for reactions parsing errors
func (c *Client) GetChatHistoryWithReactionsFallback(
	ctx context.Context,
	chatID int64,
	fromMessageID int64,
	offset int32,
	limit int32,
) (*client.Messages, error) {
	// Ensure offset is non-positive when fromMessageID is 0 (TDLib requirement)
	// Some TDLib versions may require strictly negative offset when fromMessageId is 0
	adjustedOffset := offset
	if fromMessageID == 0 {
		if offset > 0 {
			// Convert positive offset to negative when fromMessageID is 0
			adjustedOffset = -offset
			log.Printf("Adjusted offset from %d to %d (TDLib requires non-positive when fromMessageId=0)", offset, adjustedOffset)
		} else if offset == 0 {
			// Use -1 instead of 0 to ensure compatibility with TDLib
			// offset=0 should be valid, but some TDLib versions may be strict
			adjustedOffset = -1
			log.Printf("Adjusted offset from 0 to -1 for compatibility (fromMessageId=0)")
		}
	}

	// First, try standard go-tdlib approach
	messages, err := c.tdlibClient.GetChatHistory(&client.GetChatHistoryRequest{
		ChatId:        chatID,
		FromMessageId: fromMessageID,
		Offset:        adjustedOffset,
		Limit:         limit,
		OnlyLocal:     false,
	})

	if err == nil {
		return messages, nil
	}

	// Check if it's an offset error - if so, try with offset=-1
	errMsg := strings.ToLower(err.Error())
	if strings.Contains(errMsg, "offset must be non-positive") {
		log.Printf("Offset error detected, retrying with offset=-1 (fromMessageID=%d, original offset=%d)", fromMessageID, offset)
		// Try with offset=-1 (strictly negative, which should always work)
		messages, err = c.tdlibClient.GetChatHistory(&client.GetChatHistoryRequest{
			ChatId:        chatID,
			FromMessageId: fromMessageID,
			Offset:        -1,
			Limit:         limit,
			OnlyLocal:     false,
		})
		if err == nil {
			return messages, nil
		}
		// If still error, continue to check if it's reactions error
	}

	// Check if it's a reactions error
	if !isReactionsError(err) {
		return nil, err
	}

	log.Printf("Reactions error detected for chat %d, attempting recovery", chatID)

	// Try OnlyLocal with adjusted offset
	onlyLocalOffset := offset
	if fromMessageID == 0 {
		if offset > 0 {
			onlyLocalOffset = -offset
		} else if offset == 0 {
			onlyLocalOffset = -1
		}
	}
	
	messages, err = c.tdlibClient.GetChatHistory(&client.GetChatHistoryRequest{
		ChatId:        chatID,
		FromMessageId: fromMessageID,
		Offset:        onlyLocalOffset,
		Limit:         limit,
		OnlyLocal:     true,
	})

	if err == nil && len(messages.Messages) > 0 {
		log.Printf("OnlyLocal fallback succeeded for chat %d", chatID)
		return messages, nil
	}

	// Last resort: try getting messages in smaller batches and skip problematic ones
	return c.getChatHistoryWithErrorRecovery(ctx, chatID, fromMessageID, offset, limit)
}

// getChatHistoryWithErrorRecovery tries to get messages in small batches,
// skipping any that cause reactions errors
func (c *Client) getChatHistoryWithErrorRecovery(
	ctx context.Context,
	chatID int64,
	fromMessageID int64,
	offset int32,
	limit int32,
) (*client.Messages, error) {
	var allMessages []*client.Message
	currentOffset := offset
	batchSize := int32(10) // Small batches to minimize impact of errors
	maxAttempts := int(limit) * 2 // Allow skipping many batches

	// Ensure initial offset is valid for TDLib
	if fromMessageID == 0 {
		if currentOffset > 0 {
			currentOffset = -currentOffset
		} else if currentOffset == 0 {
			currentOffset = -1
		}
	}

	attempts := 0
	for len(allMessages) < int(limit) && attempts < maxAttempts {
		attempts++

		// Ensure offset is non-positive when fromMessageID is 0
		adjustedOffset := currentOffset
		if fromMessageID == 0 {
			if currentOffset > 0 {
				adjustedOffset = -currentOffset
			} else if currentOffset == 0 {
				adjustedOffset = -1
			}
		}

		req := &client.GetChatHistoryRequest{
			ChatId:        chatID,
			FromMessageId: fromMessageID,
			Offset:        adjustedOffset,
			Limit:         batchSize,
			OnlyLocal:     false,
		}

		messages, err := c.tdlibClient.GetChatHistory(req)
		if err != nil {
			if isReactionsError(err) {
				// Skip this batch and try next
				log.Printf("Skipping batch at offset %d due to reactions error (attempt %d/%d)", currentOffset, attempts, maxAttempts)
				currentOffset += batchSize
				continue
			}
			// Other error - return what we have or the error
			if len(allMessages) == 0 {
				return nil, fmt.Errorf("failed to get messages after %d attempts: %w", attempts, err)
			}
			log.Printf("Non-reactions error encountered, returning %d messages", len(allMessages))
			break
		}

		if len(messages.Messages) == 0 {
			break // No more messages
		}

		allMessages = append(allMessages, messages.Messages...)

		if len(messages.Messages) < int(batchSize) {
			break // Reached end
		}

		currentOffset += int32(len(messages.Messages))

		// Limit total messages
		if len(allMessages) >= int(limit) {
			allMessages = allMessages[:limit]
			break
		}
	}

	if len(allMessages) == 0 {
		return nil, fmt.Errorf("failed to retrieve any messages after %d attempts", attempts)
	}

	log.Printf("Successfully retrieved %d messages using error recovery (skipped %d batches)", len(allMessages), attempts-len(allMessages)/int(batchSize))

	return &client.Messages{
		TotalCount: int32(len(allMessages)),
		Messages:   allMessages,
	}, nil
}

// isReactionsError checks if an error is related to reactions
func isReactionsError(err error) bool {
	if err == nil {
		return false
	}

	errMsg := strings.ToLower(err.Error())
	hasUnmarshal := strings.Contains(errMsg, "cannot unmarshal") ||
		strings.Contains(errMsg, "unmarshal")
	hasReactions := strings.Contains(errMsg, "reactions") ||
		strings.Contains(errMsg, "interaction_info")
	hasMessagesField := strings.Contains(errMsg, "messages.messages") ||
		strings.Contains(errMsg, "message.reaction") ||
		strings.Contains(errMsg, "messageinteractioninfo")

	return hasUnmarshal && (hasReactions || hasMessagesField)
}

