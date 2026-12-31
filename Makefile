.PHONY: all test integration
all:
	go build -o bin/reefvirtd ./cmd/reefvirtd
	go build -o bin/reefctl ./cmd/reefctl
	go build -o bin/reef-archive ./cmd/reef-archive

test:
	go test -race ./...
	go vet ./...

MINNOW ?= ../MinnowVM
integration:
	$(MAKE) -C "$(MINNOW)"
	MINNOWVM="$(abspath $(MINNOW))/build/minnowvm" IMAGES="$(abspath $(MINNOW))/build" go test -race -count=1 -v ./...
