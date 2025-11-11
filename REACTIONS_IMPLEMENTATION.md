# Reactions Parsing Implementation

## Overview

This implementation provides automatic fallback handling for TDLib reactions field version mismatches. Based on the go-tdlib library structure where `MessageInteractionInfo` contains `Reactions []*MessageReaction`, the system automatically recovers from reactions parsing errors.

## Implementation Details

### Structure Understanding

From go-tdlib source code analysis:
- **`MessageInteractionInfo`**: Contains `Reactions []*MessageReaction` (expects an array)
- **`MessageReaction`**: Contains `Type`, `TotalCount`, `IsChosen`, `RecentSenderIds`
- The error occurs when TDLib returns reactions in a format that doesn't match this structure

### Components

1. **`internal/telegram/client_reactions.go`**:
   - `GetChatHistoryWithReactionsFallback()`: Main fallback method
   - `getChatHistoryWithErrorRecovery()`: Error recovery using small batches
   - `isReactionsError()`: Detects reactions-related errors

2. **`internal/parser/messages.go`**:
   - `ParseMessagesWithReactionsFallback()`: JSON parsing with reactions fixing
   - `fixReactionsField()`: Attempts to fix reactions field format issues
   - Helper functions for error detection

3. **`internal/parser/tdjson.go`**:
   - Placeholder for future direct TDLib JSON interface access
   - Currently not used (go-tdlib doesn't expose underlying client)

### How It Works

1. **Primary Attempt**: Standard `GetChatHistory()` via go-tdlib
   - If successful, returns immediately
   - If reactions error detected, proceeds to fallback

2. **First Fallback**: Try `OnlyLocal: true`
   - Uses locally cached messages (may not have reactions issues)
   - If successful, returns messages

3. **Error Recovery**: Small batch approach
   - Fetches messages in batches of 10
   - Skips any batch that causes reactions errors
   - Continues until requested limit reached or history exhausted
   - Returns successfully parsed messages

### Error Detection

The system detects reactions errors by checking for:
- JSON unmarshal errors containing "reactions" or "interaction_info"
- Error messages mentioning "messages.messages" or "message.reaction"
- Type errors related to `MessageInteractionInfo` or `MessageReaction`

### Usage

The fallback is **automatic** - no code changes needed:

```go
// This automatically uses fallback if reactions errors occur
messages, err := telegramClient.GetChatHistory(ctx, chatID, fromMessageID, offset, limit)
```

### Limitations

1. **No Raw JSON Access**: go-tdlib doesn't expose TDLib's JSON interface, so we can't intercept and fix JSON before unmarshaling
2. **Performance**: Error recovery uses small batches (10 messages), which is slower when many batches need to be skipped
3. **Incomplete Results**: If all batches in a range have reactions errors, those messages won't be returned

### Future Improvements

1. **Direct TDLib JSON Access**: Implement CGO wrapper to use TDLib's JSON interface directly
2. **Smarter Batching**: Use binary search to find problematic message ranges
3. **Caching**: Cache which message ranges have reactions issues to avoid repeated attempts

## Testing

To test:
1. Open a chat that triggers reactions errors
2. Check logs for "Reactions error detected" messages
3. Verify messages load (possibly with some skipped batches)
4. Check log output for recovery statistics

## References

- [go-tdlib MessageReaction](https://pkg.go.dev/github.com/zelenin/go-tdlib/client#MessageReaction)
- [go-tdlib MessageInteractionInfo](https://pkg.go.dev/github.com/zelenin/go-tdlib/client#MessageInteractionInfo)
- [TDLib Documentation](https://core.telegram.org/tdlib/docs/td__api_8h.html)

