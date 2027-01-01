VERSION ?= $(shell node -p 'JSON.parse(require("fs").readFileSync("mygo.json","utf8")).version')
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X github.com/Bistutu/AgentScreen/internal/buildinfo.Version=$(VERSION) -X github.com/Bistutu/AgentScreen/internal/buildinfo.Commit=$(COMMIT) -X github.com/Bistutu/AgentScreen/internal/buildinfo.BuildDate=$(DATE)

.PHONY: dev frontend test-unit-fe e2e generate vet test test-race bench build-arm64 build-amd64 build-linux build-windows package-macos clean

dev:
	CGO_ENABLED=0 go tool mygo dev

frontend:
	npm --prefix frontend run build

test-unit-fe:
	npm --prefix frontend run test:unit

e2e:
	node scripts/e2e-regression.mjs

generate:
	CGO_ENABLED=0 go tool mygo generate

vet:
	CGO_ENABLED=0 go vet ./...

test: vet test-unit-fe
	AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0 CGO_ENABLED=0 go test -count=1 ./...

test-race:
	AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0 CGO_ENABLED=1 go test -race -count=1 ./...

bench:
	AGENTSCREEN_BACKEND=mock AGENTSCREEN_ALLOW_REAL_DISPLAY=0 CGO_ENABLED=0 go test -run=^$$ -bench=. -benchmem -benchtime=100ms ./...

build-arm64: frontend
	CGO_ENABLED=0 go tool mygo build -platform darwin/arm64 -version "$(VERSION)" -skip-build-command -skip-dmg
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o "build/darwin-arm64/AgentScreen.app/Contents/MacOS/AgentScreen" ./cmd/agentscreen-app
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o "build/darwin-arm64/AgentScreen.app/Contents/MacOS/agentscreen" ./cmd/agentscreen
	codesign --force --sign - "build/darwin-arm64/AgentScreen.app/Contents/MacOS/agentscreen"
	codesign --force --sign - "build/darwin-arm64/AgentScreen.app/Contents/MacOS/AgentScreen"
	codesign --force --sign - "build/darwin-arm64/AgentScreen.app"

build-amd64: frontend
	CGO_ENABLED=0 go tool mygo build -platform darwin/amd64 -version "$(VERSION)" -skip-build-command -skip-dmg
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o "build/darwin-amd64/AgentScreen.app/Contents/MacOS/AgentScreen" ./cmd/agentscreen-app
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o "build/darwin-amd64/AgentScreen.app/Contents/MacOS/agentscreen" ./cmd/agentscreen
	codesign --force --sign - "build/darwin-amd64/AgentScreen.app/Contents/MacOS/agentscreen"
	codesign --force --sign - "build/darwin-amd64/AgentScreen.app/Contents/MacOS/AgentScreen"
	codesign --force --sign - "build/darwin-amd64/AgentScreen.app"

build-linux:
	mkdir -p dist/linux-amd64 dist/linux-arm64
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/linux-amd64/agentscreen ./cmd/agentscreen
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/linux-amd64/pngcheck ./cmd/pngcheck
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/linux-arm64/agentscreen ./cmd/agentscreen
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/linux-arm64/pngcheck ./cmd/pngcheck

build-windows:
	mkdir -p dist/windows-amd64 dist/windows-arm64
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/windows-amd64/agentscreen.exe ./cmd/agentscreen
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/windows-amd64/pngcheck.exe ./cmd/pngcheck
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/windows-arm64/agentscreen.exe ./cmd/agentscreen
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/windows-arm64/pngcheck.exe ./cmd/pngcheck

package-macos:
	bash scripts/package-macos.sh --arch arm64 --version "$(VERSION)"
	bash scripts/package-macos.sh --arch amd64 --version "$(VERSION)" --skip-frontend

clean:
	rm -rf build dist frontend/dist
