.PHONY: help setup-worktree test-sandbox check shot dev-use dev-main release

ARGS ?= status
SCENARIO ?= busy-queue
OUT ?= .orca/shots/preview.png
THEME ?=
VERSION ?=
PUSH ?= 0

help:
	@./scripts/dev.sh help

setup-worktree:
	@./scripts/dev.sh setup-worktree

test-sandbox:
	@./scripts/dev.sh test-sandbox $(ARGS)

check:
	@./scripts/dev.sh check

shot:
	@SCENARIO="$(SCENARIO)" OUT="$(OUT)" THEME="$(THEME)" ./scripts/dev.sh shot

dev-use:
	@./scripts/dev.sh dev-use

dev-main:
	@./scripts/dev.sh dev-main

release:
	@VERSION="$(VERSION)" PUSH="$(PUSH)" ./scripts/dev.sh release
