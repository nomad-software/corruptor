BINARY := corruptor

# -s -w leaves out the symbol table and debug information, which roughly
# halves the size of the binary.
LDFLAGS := -s -w

# The version shown in the window title / about info: the tag the commit is,
# or follows.
VERSION := $(shell git describe --tags --abbrev=0 2>/dev/null)
LDFLAGS += -X github.com/nomad-software/corruptor/internal/ui.version=$(VERSION)

.PHONY: build run setcap test vet check cover icons screenshot clean

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) .

run: build
	./$(BINARY)

# Grants CAP_SYS_PTRACE so Corruptor can attach to Steam/Proton games without
# running the GUI as root. Re-run after rebuilding the binary.
setcap: build
	sudo setcap cap_sys_ptrace+ep ./$(BINARY)

# Every run of the tests has a timeout, so that one that hangs fails with
# the stacks of what it was waiting on, rather than waiting forever.
TEST_TIMEOUT := 5m

test:
	go test -race -timeout $(TEST_TIMEOUT) ./...

vet:
	go vet ./...
	qute vet ./...

check: vet
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "not formatted with gofmt:"; echo "$$out"; exit 1; fi

cover:
	go test -coverprofile=/tmp/corruptor.cover -timeout $(TEST_TIMEOUT) ./...
	go tool cover -func=/tmp/corruptor.cover

# Draws the program's icon, internal/appicon/appicon.png, from
# packaging/corruptor.svg. Run it again whenever the SVG changes.
icons:
	rsvg-convert -w 256 -h 256 packaging/corruptor.svg -o internal/appicon/appicon.png

# Renders the window with sample data into docs/screenshot.png.
# Run it again whenever what the window looks like changes.
screenshot:
	mkdir -p docs
	CORRUPTOR_SCREENSHOT=$(CURDIR)/docs/screenshot.png go test -count=1 -timeout $(TEST_TIMEOUT) -run '^TestScreenshot$$' ./internal/ui/

clean:
	rm -f $(BINARY)
