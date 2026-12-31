BINARY := bin/traceguard-controller
IMAGE := traceguard-controller:local

.PHONY: build run test lint proto docker-build clean

build:
	go build -o $(BINARY) ./cmd/controller

run:
	go run ./cmd/controller

test:
	go test -race ./...

lint:
	go vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; fi

proto:
	protoc --go_out=. --go_opt=module=github.com/traceguard/controller --go-grpc_out=. --go-grpc_opt=module=github.com/traceguard/controller api/proto/trap.proto

docker-build:
	docker build -t $(IMAGE) .

clean:
	rm -rf bin/
