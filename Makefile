SHELL := /bin/bash
MYSQL_TEST_DSN ?= neverbe_dev:neverbe_dev_pass@tcp(127.0.0.1:3306)/neverbe_testing?parseTime=true&loc=UTC&charset=utf8mb4

.PHONY: dev run-testing run-prod build build-linux tidy test test-int db-sync

dev:
	ENV_FILE=.env.testing air

run-testing:
	ENV_FILE=.env.testing go run ./cmd/server

run-prod:
	ENV_FILE=.env.production go run ./cmd/server

VERSION := $(shell cat VERSION 2>/dev/null || echo 1.0.0)
LDFLAGS := -s -w -X server/internal/config.Version=$(VERSION)

build:
	go build -ldflags="$(LDFLAGS)" -o bin/server ./cmd/server

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o bin/server ./cmd/server

tidy:
	go mod tidy

test:
	go test -v ./...

test-int:
	MYSQL_TEST_DSN="$(MYSQL_TEST_DSN)" go test -v ./...

db-sync:
	mysql -u root -e "DROP DATABASE IF EXISTS neverbe_testing; CREATE DATABASE neverbe_testing CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"
	mysql -u root --default-character-set=utf8mb4 neverbe_testing < migrations/001_initial_schema.sql
	( echo "SET NAMES utf8mb4; SET FOREIGN_KEY_CHECKS=0;"; ssh neverbe "mysqldump --no-create-info --single-transaction --skip-triggers --complete-insert --default-character-set=utf8mb4 neverbe" | grep -v '999999' | sed 's|https://storage\.neverbe\.lk/|https://test-storage.neverbe.lk/|g'; echo "SET FOREIGN_KEY_CHECKS=1;" ) | mysql -u root --default-character-set=utf8mb4 neverbe_testing
