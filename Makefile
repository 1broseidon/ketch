BINARY := ketch

.PHONY: build build-check clean test test-race test-bench lint deadcode install vulncheck

build:
	go build -o $(BINARY) .

build-check:
	go build ./...

install:
	go install .

test:
	go test ./...

test-race:
	go test -race ./...

test-bench:
	go test -tags bench ./httpx/...

lint:
	golangci-lint run

deadcode:
	go run golang.org/x/tools/cmd/deadcode@v0.53.0 -test ./...

vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

clean:
	rm -f $(BINARY)
