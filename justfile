# List available commands.
default:
    @just --list

# Build ./bin/repos.
build:
    go build -o bin/repos ./cmd/repos

# Build and install repos onto PATH (GOPATH/bin).
install: build
    go install ./cmd/repos

# Run the test suite.
test:
    go test ./...

# Run the test suite with a coverage profile and print the total.
coverage:
    scripts/coverage.sh

# Format check, vet, race tests, and the cross-compile check (what CI runs).
check:
    test -z "$(gofmt -l .)" || (gofmt -l . && false)
    go vet ./...
    go test -race ./...
    for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
      GOOS=${target%/*} GOARCH=${target#*/} CGO_ENABLED=0 go build -o /dev/null ./cmd/repos || exit 1; \
    done

# Enable the repo's git hooks (conventional commit message check).
hooks:
    git config core.hooksPath .githooks
