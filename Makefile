.PHONY: build clean run test deps install

BINARY_NAME=teled
MAIN_PATH=./cmd/teled
BUILD_DIR=build
BINARY_PATH=$(BUILD_DIR)/$(BINARY_NAME)

# TDLib paths - can be overridden via environment variables
TDLIB_INCLUDE ?= /usr/local/include
TDLIB_LIB ?= /usr/local/lib

build:
	@echo "Building $(BINARY_NAME)..."
	@echo "Using TDLib include: $(TDLIB_INCLUDE)"
	@echo "Using TDLib lib: $(TDLIB_LIB)"
	@mkdir -p $(BUILD_DIR)
	@CGO_ENABLED=1 \
	 CGO_CFLAGS=-I$(TDLIB_INCLUDE) \
	 CGO_LDFLAGS="-Wl,-rpath,$(TDLIB_LIB) -L$(TDLIB_LIB) -ltdjson" \
	 go build -o $(BINARY_PATH) $(MAIN_PATH)
	@echo "Build complete: $(BINARY_PATH)"

clean:
	@echo "Cleaning..."
	@go clean
	@rm -rf $(BUILD_DIR)
	@echo "Clean complete"

run: build
	@echo "Running $(BINARY_PATH)..."
	@./$(BINARY_PATH)

test:
	@echo "Running tests..."
	@go test -v ./...

deps:
	@echo "Downloading dependencies..."
	@go mod download
	@go mod tidy

install: build
	@echo "Installing $(BINARY_NAME) to /usr/local/bin..."
	@sudo cp $(BINARY_PATH) /usr/local/bin/$(BINARY_NAME)
	@echo "Installation complete: /usr/local/bin/$(BINARY_NAME)"

# Example for custom TDLib paths:
# make build TDLIB_INCLUDE=/path/to/tdlib/include TDLIB_LIB=/path/to/tdlib/lib

