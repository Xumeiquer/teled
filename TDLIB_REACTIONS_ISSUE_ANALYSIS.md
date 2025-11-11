# TDLib Reactions Version Mismatch Issue - Analysis

## Problem Summary

When trying to load messages from certain chats (especially old chats), the API returns an error:
```
Failed to get messages due to TDLib version mismatch with reactions field. 
This chat contains messages with reactions that are incompatible with the current TDLib client version. 
Please try using the search functionality instead.
```

## Root Cause

1. **Version Mismatch**: There's a version incompatibility between:
   - The TDLib library version (C++ library that communicates with Telegram)
   - The `go-tdlib` client library (Go bindings for TDLib)

2. **Reactions Field Format**: The issue occurs when TDLib returns messages with a `reactions` field (or `interaction_info` field) in a format that the `go-tdlib` client library cannot unmarshal into the Go structs.

3. **JSON Unmarshaling Failure**: When `GetChatHistory` is called, TDLib returns JSON that includes message reactions, but the Go structs in `go-tdlib` expect a different format (likely an array `[]*client.MessageReaction` but receiving an object).

## Current Error Detection

The error is detected in `isReactionsUnmarshalError()` function (`internal/api/server.go:1214-1248`):

```go
func isReactionsUnmarshalError(err error) bool {
    // Checks for:
    // 1. JSON unmarshal errors containing "reactions" or "interaction_info"
    // 2. json.UnmarshalTypeError with reaction/interaction fields
    // 3. Pattern: "cannot unmarshal" + "reactions" + "messages.messages"
}
```

## Where the Error Occurs

The error happens in these endpoints:
1. **`/api/chats/{chatId}/messages`** - `handleChatMessages()` (line 352)
2. **`/api/chats/{chatId}/messages/search`** - `handleSearchChatMessagesFallback()` (line 462)
3. **`/api/chats/{chatId}/media`** - `handleSearchChatMedia()` (line 603)

All of these use `GetChatHistory()` which calls TDLib's `GetChatHistory` method.

## Current Workarounds

### 1. Search Functionality (Partial Workaround)
The error message suggests using search, but:
- `handleSearchChatMessagesFallback()` also uses `GetChatHistory()` internally
- `handleSearchChatMedia()` also uses `GetChatHistory()` internally
- **So search also fails with the same error!**

### 2. Chat List (Silent Skip)
In `handleGetChats()`, chats with reactions errors are silently skipped (line 179-184), so they don't appear in the chat list.

## Potential Solutions

### Option 1: Use `OnlyLocal: true` (May Help)
The `GetChatHistoryRequest` has an `OnlyLocal` parameter. Currently it's set to `false`. 
- **Try**: Set `OnlyLocal: true` to only get locally cached messages
- **Pros**: Might avoid the reactions field if it's only in server responses
- **Cons**: May return fewer/no messages if not cached locally

### Option 2: Individual Message Fetching (Slow but Reliable)
Instead of `GetChatHistory`, use `GetMessage()` in a loop:
- **How**: Get message IDs from somewhere (chat info, or try sequential IDs)
- **Pros**: Individual messages might not trigger the reactions unmarshal error
- **Cons**: Very slow, requires knowing message IDs, may still fail

### Option 3: Update go-tdlib Library
- Check if there's a newer version of `go-tdlib` that handles reactions correctly
- Update the library to match the TDLib version
- **Pros**: Permanent fix
- **Cons**: May require code changes, might not exist yet

### Option 4: Raw JSON Parsing (Complex)
- Bypass `go-tdlib` structs and parse JSON manually
- Skip the reactions field during parsing
- **Pros**: Full control
- **Cons**: Complex, requires understanding TDLib JSON format, loses type safety

### Option 5: Try Smaller Batches with Error Recovery
- Try fetching with smaller limits (e.g., 1-10 messages at a time)
- If a batch fails, skip it and continue
- **Pros**: Might work around the issue
- **Cons**: Slow, may still fail, incomplete results

### Option 6: Use Search with Wildcard (If Available)
- Try using search with a very broad query (like "*" or empty)
- Some search methods might handle reactions differently
- **Pros**: Uses different code path
- **Cons**: May not be available, may still fail

## Recommended Investigation Steps

1. **Check TDLib and go-tdlib versions**:
   ```bash
   # Check what version of TDLib is being used
   # Check what version of go-tdlib is in go.mod
   ```

2. **Enable detailed error logging**:
   - Log the full error message and stack trace
   - Log the actual JSON structure if possible
   - This will help identify the exact format mismatch

3. **Test `OnlyLocal: true`**:
   - Modify `GetChatHistory` to try `OnlyLocal: true` first
   - If it works, use it as a fallback

4. **Check go-tdlib GitHub issues**:
   - Search for "reactions" or "interaction_info" issues
   - See if there's a known fix or workaround

5. **Try updating dependencies**:
   - Update `go-tdlib` to the latest version
   - Update TDLib if possible
   - Test if newer versions handle this better

## Code Locations

- Error detection: `internal/api/server.go:1214-1248` (`isReactionsUnmarshalError`)
- Main handler: `internal/api/server.go:296-420` (`handleChatMessages`)
- Client wrapper: `internal/telegram/client.go:138-146` (`GetChatHistory`)
- Search fallback: `internal/api/server.go:457-535` (`handleSearchChatMessagesFallback`)

## Next Steps

1. Add detailed logging to capture the exact error structure
2. Test `OnlyLocal: true` as a workaround
3. Check for go-tdlib updates
4. Consider implementing a fallback mechanism that tries multiple approaches

