AIR ?= $(shell go env GOPATH)/bin/air

.PHONY: dev

# Live reload with air. Variables are read from .env when the file exists.
dev:
	set -a; if [ -f .env ]; then . ./.env; fi; set +a; GOWORK=off $(AIR)
