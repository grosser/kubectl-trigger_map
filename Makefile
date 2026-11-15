# default task since it's first
.PHONY: all
all: build test

BINARY = kubectl-trigger_map
$(BINARY): *.go pkg/triggermap/*.go go.mod go.sum
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o $(BINARY)

.PHONY: build
build: $(BINARY) ## Build binary

.PHONY: test
test: ## Unit test
	go test ./... -timeout 1m

LOCALBIN ?= $(HOME)/.local/bin
.PHONY: install
install: build ## Install binary to ~/.local/bin
	mkdir -p $(LOCALBIN)
	cp $(BINARY) $(LOCALBIN)/$(BINARY)
