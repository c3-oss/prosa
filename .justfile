set shell := ["/bin/bash", "-c"]

BIN := "bin"
CLI := "bin/prosa"

# --------------------------------------------------------------------------------------------------

_help:
    @just --list

# --------------------------------------------------------------------------------------------------

# install protobuf generators into ./bin
tools:
    @mkdir -p {{ BIN }}
    GOBIN="$PWD/{{ BIN }}" go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.0
    GOBIN="$PWD/{{ BIN }}" go install connectrpc.com/connect/cmd/protoc-gen-connect-go@v1.18.0

# regenerate protobuf Go code
gen: tools
    PATH="$PWD/{{ BIN }}:$PATH" buf lint
    PATH="$PWD/{{ BIN }}:$PATH" buf generate
    if command -v gofumpt >/dev/null 2>&1; then gofumpt -w gen/; fi

# build all prosa binaries into bin/
build:
    @mkdir -p {{ BIN }}
    go build -o {{ BIN }}/ ./cmd/...

# build then run bin/prosa with the given args
run *ARGS:
    @just build
    @{{ CLI }} {{ ARGS }}

# run go test ./...
test:
    go test ./...

# run black-box CLI integration tests
test-integration:
    go test -tags=testintegration -count=1 ./internal/cli -run TestCLIEndToEnd

# run the test suite with the race detector
test-race:
    go test -race -count=1 ./...

# coverage profile + per-function totals
cover:
    go test -coverprofile=coverage.out ./...
    go tool cover -func=coverage.out | tail -20

# write docs/panel/parts.md from the gallery of the panel
parts:
    go test ./internal/panel -run TestPartsFileIsCurrent -write-parts

# go vet ./...
vet:
    go vet ./...

# format tracked Go files
fmt:
    @command -v gofumpt >/dev/null 2>&1 || { echo "gofumpt is required: go install mvdan.cc/gofumpt@latest"; exit 127; }
    git ls-files -z -- "*.go" | xargs -0 gofumpt -w

# golangci-lint
lint:
    golangci-lint run ./...

# lint agent-facing configuration and prompts
lint-agents:
    pnpm exec agnix .claude/agents .claude/settings.json .codex .agents/agents .agents/review.md .agents/prompts .agents/skills/prosa-*

# lint tracked Markdown files
lint-md:
    git ls-files -z -- "*.md" | xargs -0 markdownlint-cli2 --no-globs

# check links in tracked Markdown files
lint-links:
    git ls-files -z -- "*.md" | xargs -0 lychee --no-progress --verbose

# check the current tree for secrets
lint-secrets:
    gitleaks detect --source . --no-git --redact --verbose

# offline npm package layout and shim checks
npm-check:
    ./scripts/publish-npm.test.sh

# focused non-Go quality gates
quality: lint-md lint-links lint-agents lint-secrets npm-check

# local pre-push hook gate
hooks-pre-push: quality

# go mod tidy
tidy:
    go mod tidy

# verify go.mod/go.sum are already tidy
tidy-check:
    go mod tidy
    git diff --exit-code -- go.mod go.sum

# verify generated code is already committed
gen-check: gen
    git diff --exit-code -- gen/

# local CI lane
ci: tidy-check gen-check vet lint test-race test-integration build
    git diff --exit-code

# goreleaser dry run for local release validation
snapshot:
    @command -v goreleaser >/dev/null 2>&1 || { echo "goreleaser is required for just snapshot"; exit 127; }
    goreleaser release --snapshot --clean

# build all three local Docker images (prosa, prosa-server, prosa-panel)
docker-build:
    docker build -t prosa:local        --target prosa        .
    docker build -t prosa-server:local --target prosa-server .
    docker build -t prosa-panel:local  --target prosa-panel  .

# remove build outputs
clean:
    rm -rf {{ BIN }} dist coverage.out coverage.txt coverage.html *.test
