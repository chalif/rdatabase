GO ?= go
GOCACHE_DIR ?= $(CURDIR)/.gocache

.PHONY: build run test vet test-sdks test-go-sdk test-node test-python test-php test-ruby test-swift test-kotlin docker-up docker-down e2e

build:
	GOCACHE=$(GOCACHE_DIR)/build GOMODCACHE=$(GOCACHE_DIR)/mod $(GO) build -o bin/rdatabase ./cmd/rdatabase

run:
	GOCACHE=$(GOCACHE_DIR)/build GOMODCACHE=$(GOCACHE_DIR)/mod $(GO) run ./cmd/rdatabase

test:
	GOCACHE=$(GOCACHE_DIR)/build GOMODCACHE=$(GOCACHE_DIR)/mod $(GO) test ./...

vet:
	GOCACHE=$(GOCACHE_DIR)/build GOMODCACHE=$(GOCACHE_DIR)/mod $(GO) vet ./...

test-go-sdk:
	cd sdk/go && GOCACHE=$(GOCACHE_DIR)/build GOMODCACHE=$(GOCACHE_DIR)/mod $(GO) test ./...

test-node:
	cd sdk/node && npm test

test-python:
	cd sdk/python && python3 -m unittest discover -s tests -v

test-php:
	find sdk/php/src -name '*.php' -exec php -l {} \;

test-ruby:
	cd sdk/ruby && ruby -Ilib test/test_client.rb

test-swift:
	cd sdk/swift && swift test --disable-sandbox

test-kotlin:
	cd sdk/kotlin && ./gradlew test --no-daemon

test-sdks: test-go-sdk test-node test-python test-php test-ruby

docker-up:
	docker compose up -d --build

docker-down:
	docker compose down

e2e:
	./scripts/e2e.sh
