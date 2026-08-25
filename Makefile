.PHONY: generate clean test lint help

# ============================================================================
# Configuration
# ============================================================================

ABI_DIR := abi
BINDINGS_DIR := bindings
ABIGEN := abigen

# Auto-discover ABI files and map to output files
ABI_FILES := $(wildcard $(ABI_DIR)/*.json)
GO_FILES := $(patsubst $(ABI_DIR)/%.json,$(BINDINGS_DIR)/%.go,$(ABI_FILES))

# ============================================================================
# Targets
# ============================================================================

help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Available targets:'
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  %-20s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

generate: $(BINDINGS_DIR) $(GO_FILES) ## Generate all bindings from abi/*.json
	@echo "✓ Generated $(words $(GO_FILES)) binding(s)"

# Pattern rule: abi/NAME.json -> bindings/NAME.go (with --type capitalized)
$(BINDINGS_DIR)/%.go: $(ABI_DIR)/%.json
	@FIRST=$$(echo '$*' | cut -c1 | tr a-z A-Z); \
	REST=$$(echo '$*' | cut -c2-); \
	TYPE="$$FIRST$$REST"; \
	echo "  → Generating $$TYPE..."; \
	$(ABIGEN) --abi $< --pkg bindings --type "$$TYPE" --out $@ --v2

$(BINDINGS_DIR):
	@mkdir -p $@

clean: ## Remove generated bindings
	@rm -rf $(BINDINGS_DIR)

# ============================================================================
# Development helpers
# ============================================================================

test: ## Vet and test the root module and the cmd/multicallfix submodule
	@go vet ./... && go test ./...
	@cd cmd/multicallfix && go vet ./... && go test ./...
	@echo "✓ All tests passed"

lint: ## Run golangci-lint (both modules)
	@golangci-lint run ./...
	@cd cmd/multicallfix && golangci-lint run ./...

.DEFAULT_GOAL := help
