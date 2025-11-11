package parser

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/zelenin/go-tdlib/client"
)

// ParseMessagesWithReactionsFallback attempts to parse messages, handling reactions errors
// by removing or fixing the reactions field before unmarshaling
func ParseMessagesWithReactionsFallback(jsonData []byte) (*client.Messages, error) {
	// First, try standard parsing
	var messages client.Messages
	err := json.Unmarshal(jsonData, &messages)
	if err == nil {
		return &messages, nil
	}

	// Check if it's a reactions error
	if !isReactionsUnmarshalError(err) {
		return nil, fmt.Errorf("failed to parse messages: %w", err)
	}

	log.Printf("Reactions unmarshal error detected, attempting to fix JSON")

	// Parse into a map to manipulate the JSON
	var responseMap map[string]interface{}
	if err := json.Unmarshal(jsonData, &responseMap); err != nil {
		return nil, fmt.Errorf("failed to parse response as map: %w", err)
	}

	// Fix messages array
	messagesRaw, ok := responseMap["messages"].([]interface{})
	if !ok {
		return nil, fmt.Errorf("messages field not found or not an array")
	}

	// Process each message to fix reactions
	var fixedMessages []map[string]interface{}
	for i, msgRaw := range messagesRaw {
		msgMap, ok := msgRaw.(map[string]interface{})
		if !ok {
			log.Printf("Message %d is not a map, skipping", i)
			continue
		}

		// Fix interaction_info.reactions if it exists
		if interactionInfo, ok := msgMap["interaction_info"].(map[string]interface{}); ok {
			// Check if reactions field exists and is problematic
			if reactions, exists := interactionInfo["reactions"]; exists {
				// Try to fix reactions - it might be an object instead of array
				fixedReactions := fixReactionsField(reactions)
				if fixedReactions != nil {
					interactionInfo["reactions"] = fixedReactions
					log.Printf("Fixed reactions field in message %d", i)
				} else {
					// If we can't fix it, remove it
					delete(interactionInfo, "reactions")
					log.Printf("Removed problematic reactions field from message %d", i)
				}
			}
		}

		fixedMessages = append(fixedMessages, msgMap)
	}

	// Update the response
	responseMap["messages"] = fixedMessages

	// Marshal back to JSON
	fixedJSON, err := json.Marshal(responseMap)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal fixed response: %w", err)
	}

	// Try to unmarshal again
	if err := json.Unmarshal(fixedJSON, &messages); err != nil {
		return nil, fmt.Errorf("failed to unmarshal fixed messages: %w", err)
	}

	log.Printf("Successfully parsed %d messages after fixing reactions", len(messages.Messages))
	return &messages, nil
}

// fixReactionsField attempts to fix the reactions field format
// Reactions should be []*MessageReaction (array), but might come as an object
func fixReactionsField(reactions interface{}) interface{} {
	// If it's already an array, return as-is
	if reactionsArray, ok := reactions.([]interface{}); ok {
		return reactionsArray
	}

	// If it's an object, try to extract reactions array from it
	if reactionsObj, ok := reactions.(map[string]interface{}); ok {
		// Check if it has a "reactions" field (nested structure)
		if nestedReactions, exists := reactionsObj["reactions"]; exists {
			if reactionsArray, ok := nestedReactions.([]interface{}); ok {
				return reactionsArray
			}
		}

		// Check if it's a MessageReactions object with a reactions array
		if reactionsArray, exists := reactionsObj["reactions"]; exists {
			if arr, ok := reactionsArray.([]interface{}); ok {
				return arr
			}
		}

		// If it's a single reaction object, wrap it in an array
		if reactionsObj["@type"] == "messageReaction" || reactionsObj["type"] != nil {
			return []interface{}{reactionsObj}
		}

		// Can't fix it, return nil to indicate removal
		return nil
	}

	// Unknown format, return nil to indicate removal
	return nil
}

// isReactionsUnmarshalError checks if an error is related to reactions unmarshaling
func isReactionsUnmarshalError(err error) bool {
	if err == nil {
		return false
	}

	errMsgLower := strings.ToLower(fmt.Sprintf("%v", err))

	// Check for JSON unmarshal errors related to reactions
	hasUnmarshal := contains(errMsgLower, "cannot unmarshal") ||
		contains(errMsgLower, "unmarshal")
	hasReactions := contains(errMsgLower, "reactions") ||
		contains(errMsgLower, "interaction_info")
	hasMessagesField := contains(errMsgLower, "messages.messages") ||
		contains(errMsgLower, "message.reaction")

	// Check for json.UnmarshalTypeError
	var jsonErr *json.UnmarshalTypeError
	if err := json.Unmarshal([]byte(""), &jsonErr); err == nil {
		// This is a type check, not actual unmarshaling
	}
	// Actually check using errors.As
	jsonErr = nil
	if err != nil {
		// Try to extract type error info from error message
		if contains(errMsgLower, "messageinteractioninfo") || contains(errMsgLower, "messagereaction") {
			return true
		}
	}

	return hasUnmarshal && (hasReactions || hasMessagesField)
}

func contains(s, substr string) bool {
	if len(s) < len(substr) {
		return false
	}
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

