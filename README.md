# Teled - Telegram Download Daemon

A Telegram client daemon focused on downloading content from chats, groups, and channels. The daemon provides an HTTP API that UI clients can connect to for interacting with Telegram.

## Features

- **Download-focused**: Specialized in downloading files and media from Telegram
- **Daemon architecture**: Runs as a background service with HTTP API
- **Multiple content types**: Supports photos, videos, documents, audio, voice notes, and more
- **Progress tracking**: Real-time download progress monitoring
- **Chat history download**: Download all files from a chat's history
- **RESTful API**: Easy integration with UI clients

## Prerequisites

1. **TDLib**: You need to build and install TDLib. Follow the [TDLib build instructions](https://github.com/tdlib/td#building) or use this build generator https://tdlib.github.io/td/build.html with the option to install to `/usr/local` checked.

   **Note**: If you install TDLib to a custom location, you'll need to specify the paths when building:
   ```bash
   make build TDLIB_INCLUDE=/path/to/tdlib/include TDLIB_LIB=/path/to/tdlib/lib
   ```

2. **Go**: Go 1.21 or later

3. **Telegram API credentials**: 
   - Get your `api_id` and `api_hash` from [my.telegram.org](https://my.telegram.org)
   - Or use a bot token if you prefer bot authentication

## Installation

1. Clone the repository:
```bash
git clone https://github.com/Xumeiquer/teled.git
cd teled
```

2. Install dependencies:
```bash
go mod download
```

3. Build the daemon:

   **If TDLib is installed to `/usr/local` (default):**
   ```bash
   make build
   # or
   go build -o teled ./cmd/teled
   ```

   **If TDLib is installed to a custom location:**
   ```bash
   make build TDLIB_INCLUDE=/path/to/tdlib/include TDLIB_LIB=/path/to/tdlib/lib
   # or manually:
   CGO_ENABLED=1 \
   CGO_CFLAGS=-I/path/to/tdlib/include \
   CGO_LDFLAGS="-Wl,-rpath,/path/to/tdlib/lib -L/path/to/tdlib/lib -ltdjson" \
   go build -o teled ./cmd/teled
   ```

## Configuration

The daemon is configured using a JSON configuration file. By default, it looks for `config.json` in the current directory. You can specify a different path using the `CONFIG_FILE` environment variable.

### Configuration File

Create a `config.json` file (you can copy `config.json.example` as a starting point):

```json
{
  "api_id": 12345,
  "api_hash": "abcdef0123456789abcdef0123456789",
  "database_dir": ".tdlib/database",
  "files_dir": ".tdlib/files",
  "download_dir": "downloads",
  "api_port": 8080,
  "use_test_dc": false,
  "bot_token": "",
  "log_level": 1
}
```

### Configuration Fields

#### Required
- `api_id`: Your Telegram API ID (get from [my.telegram.org](https://my.telegram.org))
- `api_hash`: Your Telegram API hash

#### Optional
- `bot_token`: Bot token (if using bot authentication instead of user authentication)
- `database_dir`: TDLib database directory (default: `.tdlib/database`)
- `files_dir`: TDLib files directory (default: `.tdlib/files`)
- `download_dir`: Directory where downloaded files are saved (default: `downloads`)
- `api_port`: HTTP API server port (default: `8080`)
- `use_test_dc`: Use test data center (default: `false`)
- `log_level`: TDLib log verbosity level (default: `1`)

### Environment Variable Override

Environment variables can override config file values (useful for deployment):
- `TELEGRAM_API_ID` - overrides `api_id`
- `TELEGRAM_API_HASH` - overrides `api_hash`
- `TELEGRAM_BOT_TOKEN` - overrides `bot_token`
- `TELEGRAM_DB_DIR` - overrides `database_dir`
- `TELEGRAM_FILES_DIR` - overrides `files_dir`
- `DOWNLOAD_DIR` - overrides `download_dir`
- `API_PORT` - overrides `api_port`
- `USE_TEST_DC` - overrides `use_test_dc` (set to `"true"` to enable)
- `LOG_LEVEL` - overrides `log_level`
- `CONFIG_FILE` - specifies path to config file (default: `config.json`)

### Example

```bash
# Create config.json from example
cp config.json.example config.json
# Edit config.json with your API credentials

# Run with default config.json
./build/teled

# Or use a custom config file via command-line flag
./build/teled -config /path/to/my-config.json
# or using shorthand
./build/teled -c /path/to/my-config.json

# Or use environment variable
CONFIG_FILE=/path/to/my-config.json ./build/teled
```

**Priority order for config file location:**
1. Command-line flag (`-config` or `-c`)
2. Environment variable (`CONFIG_FILE`)
3. Default (`config.json` in current directory)

## Usage

### Starting the Daemon

```bash
# Using default config.json
./build/teled

# Using custom config file
./build/teled -config /path/to/config.json

# Show help message
./build/teled --help
# or
./build/teled -h

# Show version information
./build/teled --version
# or
./build/teled -v
```

On first run, if using user authentication (not bot token), you'll need to authenticate:
- Enter your phone number
- Enter the verification code sent to Telegram
- If 2FA is enabled, enter your password

The daemon will start the HTTP API server on the configured port (default: 8080).

### API Endpoints

#### Health Check
```
GET /health
```

#### Get User Info
```
GET /api/me
```

#### List Chats
```
GET /api/chats?limit=100
```

#### Search Public Chats
```
GET /api/chats/search?query=telegram
```

Searches for public chats, groups, and channels by query string. Returns a list of matching public chats.

**Query Parameters:**
- `query` (required): Search query string
- `limit` (optional): Maximum number of results (default: 20, max: 100)

**Example:**
```bash
curl "http://localhost:8080/api/chats/search?query=telegram"
```

#### Get Chat Details
```
GET /api/chats/{chatId}
```

#### Get Chat Messages
```
GET /api/chats/{chatId}/messages?limit=50&offset=0
```

#### Search Messages in a Chat
```
GET /api/chats/{chatId}/messages/search?query=keyword&limit=50
```

Searches for messages containing the specified query string within a specific chat, group, or channel.

**Query Parameters:**
- `query` (required): Search query string to find in messages
- `limit` (optional): Maximum number of results (default: 50, max: 100)

**Example:**
```bash
curl "http://localhost:8080/api/chats/123456789/messages/search?query=python&limit=20"
```

#### Download a Message
```
POST /api/messages/{chatId}/{messageId}/download
```

Returns:
```json
{
  "task_id": "1234567890_12345"
}
```

#### Download All Files from a Chat
```
POST /api/chats/{chatId}/download?limit=1000
```

#### Get All Download Tasks
```
GET /api/downloads
```

#### Get Download Task Status
```
GET /api/downloads/{taskId}
```

### Example API Usage

#### List all chats:
```bash
curl http://localhost:8080/api/chats
```

#### Search for public chats:
```bash
curl "http://localhost:8080/api/chats/search?query=telegram"
```

#### Get messages from a chat:
```bash
curl http://localhost:8080/api/chats/123456789/messages?limit=50
```

#### Search messages in a chat:
```bash
curl "http://localhost:8080/api/chats/123456789/messages/search?query=python"
```

#### Download a specific message:
```bash
curl -X POST http://localhost:8080/api/messages/123456789/12345/download
```

#### Check download status:
```bash
curl http://localhost:8080/api/downloads/123456789_12345
```

#### Download all files from a chat:
```bash
curl -X POST http://localhost:8080/api/chats/123456789/download
```

## Download Task Status

Each download task has the following statuses:
- `pending`: Download queued but not started
- `downloading`: Currently downloading
- `completed`: Download finished successfully
- `failed`: Download failed (check error message)

## Project Structure

```
teled/
├── cmd/
│   └── teled/
│       └── main.go          # Daemon entry point
├── internal/
│   ├── api/
│   │   └── server.go        # HTTP API server
│   ├── config/
│   │   └── config.go        # Configuration management
│   ├── downloader/
│   │   └── downloader.go    # Download manager
│   └── telegram/
│       └── client.go        # TDLib client wrapper
├── go.mod
├── go.sum
└── README.md
```

## Building

### Prerequisites

Before building, ensure you have:

1. **TDLib installed**: Follow the [TDLib build instructions](https://github.com/tdlib/td#building)
   - Recommended: Install to `/usr/local` (default)
   - Or note your custom installation path

2. **Go 1.21 or later**: Check with `go version`

3. **CGO enabled**: Required for TDLib integration (enabled by default)

### Build Steps

#### Option 1: Using Make (Recommended)

**If TDLib is installed to `/usr/local` (default):**
```bash
# Download dependencies
make deps

# Build the binary
make build

# The binary will be in build/teled
./build/teled
```

**If TDLib is installed to a custom location:**
```bash
make build TDLIB_INCLUDE=/path/to/tdlib/include TDLIB_LIB=/path/to/tdlib/lib
```

#### Option 2: Using Go Build Directly

**If TDLib is installed to `/usr/local` (default):**
```bash
# Download dependencies
go mod download

# Build
CGO_ENABLED=1 \
CGO_CFLAGS=-I/usr/local/include \
CGO_LDFLAGS="-Wl,-rpath,/usr/local/lib -L/usr/local/lib -ltdjson" \
go build -o teled ./cmd/teled
```

**If TDLib is installed to a custom location:**
```bash
CGO_ENABLED=1 \
CGO_CFLAGS=-I/path/to/tdlib/include \
CGO_LDFLAGS="-Wl,-rpath,/path/to/tdlib/lib -L/path/to/tdlib/lib -ltdjson" \
go build -o teled ./cmd/teled
```

### Build Output

The build process creates:
- Binary: `build/teled` (or `teled` if using `go build` directly)
- The binary is a standalone executable that includes all dependencies

### Troubleshooting Build Issues

**Issue: "cannot find -ltdjson"**
- Solution: Ensure TDLib is installed and specify correct library path:
  ```bash
  make build TDLIB_LIB=/path/to/tdlib/lib
  ```

**Issue: "td/telegram/td_json_client.h: No such file or directory"**
- Solution: Ensure TDLib headers are installed and specify correct include path:
  ```bash
  make build TDLIB_INCLUDE=/path/to/tdlib/include
  ```

**Issue: "undefined reference" errors**
- Solution: Make sure TDLib was built with all required dependencies (OpenSSL, zlib, etc.)

### Installation

After building, you can install the binary system-wide:

```bash
make install
# This copies build/teled to /usr/local/bin/teled
```

Or manually:
```bash
sudo cp build/teled /usr/local/bin/
```

## Development

### Building

```bash
go build -o teled ./cmd/teled
```

### Running Tests

```bash
go test ./...
```

## License

MIT

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

## Notes

- The daemon stores TDLib data in `.tdlib/` directory by default
- Downloaded files are saved to the `downloads/` directory (or configured directory
- Make sure you have enough disk space for downloads
- The daemon respects Telegram rate limits

