GO ?= go
UNAME_S := $(shell uname -s)

.PHONY: build test vet check app clean

build:
	$(GO) build -o hh .

test:
	$(GO) test -race ./...
ifeq ($(UNAME_S),Darwin)
	cd gui && swift test
endif

vet:
	$(GO) vet ./...

check: vet test

# Assemble dist/HH.app from the SwiftPM build (macOS only).
app:
ifneq ($(UNAME_S),Darwin)
	$(error make app requires macOS)
endif
	cd gui && swift build -c release --product HHApp
	rm -rf dist/HH.app
	mkdir -p dist/HH.app/Contents/MacOS
	cp gui/.build/release/HHApp dist/HH.app/Contents/MacOS/HH
	cp gui/Info.plist dist/HH.app/Contents/Info.plist
	codesign --force --sign - dist/HH.app
	@echo "dist/HH.app ready"

clean:
	rm -rf hh dist gui/.build
