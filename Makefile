export GOTOOLCHAIN := local
export GOPROXY := off
export CGO_ENABLED := 0

.PHONY: build test test-rex brew-install install release-prepare release-check

build:
	mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/fzf-rex.tmp ./cmd/fzf-rex
	mv -f bin/fzf-rex.tmp bin/fzf-rex

brew-install: build
	go run ./tools/brew-local --binary "$(CURDIR)/bin/fzf-rex"

install: brew-install

release-prepare:
	go run ./tools/release

release-check:
	go run ./tools/release --check

test:
	go test -count=1 ./...

test-rex:
	@test -n "$(REX_SERVER)" || { echo 'Set REX_SERVER to an explicit local Unix endpoint.' >&2; exit 1; }
	FZF_REX_TEST_SERVER="$(REX_SERVER)" go test -count=1 -run '^TestRexIntegration$$' -v ./tests
