.PHONY: proto build-ui build-go build clean dev-cluster test

GOPATH_BIN := $(shell go env GOPATH)/bin

proto:
	PATH="$$PATH:$(GOPATH_BIN)" protoc -I proto \
		--go_out=gen --go_opt=paths=source_relative \
		--go-grpc_out=gen --go-grpc_opt=paths=source_relative \
		proto/cluster/v1/cluster.proto

build-ui:
	cd web && npm run build
	rm -rf internal/master/dist/*
	cp -R web/out/. internal/master/dist/

build-go:
	mkdir -p bin
	CGO_ENABLED=0 go build -o bin/vexpaas-master ./cmd/vexpaas-master
	CGO_ENABLED=0 go build -o bin/vexpaas-worker ./cmd/vexpaas-worker

build: build-ui build-go

test:
	go test -v ./...

clean:
	rm -rf bin web/out web/.next
