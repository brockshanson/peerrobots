
BINDIR ?= $(HOME)/.local/bin
MODULE := github.com/peerrobots/peerrobots
STAMP  := $(MODULE)/internal/peer/buildinfo

GO_FLOOR := $(shell awk '$$1 == "go" {print $$2}' go.mod)
GO_LOCAL := $(shell go env GOVERSION 2>/dev/null | sed 's/^go//')

ifneq ($(wildcard .git),)
COMMIT   := $(shell git rev-parse HEAD)
TAG      := $(shell git describe --tags --exact-match 2>/dev/null)
DESCRIBE := $(shell git describe --tags --always)
DIRTY    := $(shell status="$$(git status --porcelain --untracked-files=no)" && test -z "$$status" && echo false || echo true)
else
DIRTY    := true
endif

PEER_MARK := github.com/peerrobots/peerrobots/cmd/peer

.PHONY: build install uninstall-rollback uninstall preflight peer-tui demos-verify demos-hero-verify lint-comments guard

preflight:
	@test -n "$(GO_LOCAL)" || { \
	  echo "peer install: no Go toolchain found on PATH; go.mod requires go >= $(GO_FLOOR)." >&2; \
	  echo "peer install: install Go $(GO_FLOOR) or newer, then re-run." >&2; \
	  exit 1; }
	@awk -v local="$(GO_LOCAL)" -v floor="$(GO_FLOOR)" 'BEGIN { \
	  split(local, l, "."); split(floor, f, "."); \
	  for (i = 1; i <= 3; i++) { li = l[i] + 0; fi = f[i] + 0; \
	    if (li > fi) exit 0; if (li < fi) exit 1 } exit 0 }' || { \
	  echo "peer install: Go toolchain too old: go.mod requires go >= $(GO_FLOOR), found go $(GO_LOCAL)." >&2; \
	  exit 1; }

build: preflight
	@mkdir -p bin
	go build -trimpath -buildvcs=false -ldflags "-X $(STAMP).Version=$(DESCRIBE) -X $(STAMP).Commit=$(COMMIT) -X $(STAMP).Dirty=$(DIRTY)" -o bin/peer ./cmd/peer
	@./bin/peer version
	go build -trimpath -buildvcs=false -ldflags "-X $(STAMP).Version=$(DESCRIBE) -X $(STAMP).Commit=$(COMMIT) -X $(STAMP).Dirty=$(DIRTY)" -o bin/peer-setup ./cmd/peer-setup
	@./bin/peer-setup version

peer-tui: preflight
	@mkdir -p bin
	go build -trimpath -o bin/peer-tui ./cmd/peer-tui
	@echo "peer-tui: built bin/peer-tui — run it with ./bin/peer-tui"

install: preflight
	@test -n "$(TAG)" || { \
	  echo "peer install: refusing: HEAD is not an exact release tag (git describe: $(DESCRIBE))." >&2; \
	  echo "peer install: check out the release tag in a clean checkout and re-run; an untagged build must not become the installed binary (peer-deployment.md §3.3)." >&2; \
	  exit 1; }
	@test "$(DIRTY)" = "false" || { \
	  echo "peer install: refusing: the working tree has tracked modifications; a dirty tree must never produce a shared-state-capable build (peer-deployment.md §3.2):" >&2; \
	  git status --porcelain --untracked-files=no >&2; \
	  exit 1; }
	@for f in "$(BINDIR)/peer" "$(BINDIR)/peer.prev" "$(BINDIR)/peer-setup" "$(BINDIR)/peer-setup.prev"; do \
	  if [ -e "$$f" ] && ! LC_ALL=C grep -qF '$(PEER_MARK)' "$$f"; then \
	    echo "peer install: refusing: $$f is another program; move it, or set BINDIR to another folder." >&2; exit 1; \
	  fi; \
	done
	@mkdir -p "$(BINDIR)"
	@peer_staging="$(BINDIR)/.peer.staging.$$$$"; \
	setup_staging="$(BINDIR)/.peer-setup.staging.$$$$"; \
	trap 'rm -f "$$peer_staging" "$$setup_staging"' EXIT; \
	go build -trimpath -ldflags "-X $(STAMP).Version=$(TAG) -X $(STAMP).Commit=$(COMMIT) -X $(STAMP).Dirty=false" -o "$$peer_staging" ./cmd/peer || exit 1; \
	out="$$("$$peer_staging" version --json)" || { \
	  echo "peer install: self-check failed: staged binary would not run 'version --json'." >&2; exit 1; }; \
	case "$$out" in \
	  *'"stamped":true'*'"dirty":false'*) : ;; \
	  *) echo "peer install: self-check failed: stamp missing or dirty in: $$out" >&2; exit 1 ;; \
	esac; \
	go build -trimpath -ldflags "-X $(STAMP).Version=$(TAG) -X $(STAMP).Commit=$(COMMIT) -X $(STAMP).Dirty=false" -o "$$setup_staging" ./cmd/peer-setup || exit 1; \
	out="$$("$$setup_staging" version --json)" || { \
	  echo "peer install: self-check failed: staged peer-setup would not run 'version --json'." >&2; exit 1; }; \
	case "$$out" in \
	  *'"stamped":true'*'"dirty":false'*) : ;; \
	  *) echo "peer install: self-check failed: peer-setup stamp missing or dirty in: $$out" >&2; exit 1 ;; \
	esac; \
	if [ -e "$(BINDIR)/peer" ]; then mv -f "$(BINDIR)/peer" "$(BINDIR)/peer.prev"; fi; \
	if [ -e "$(BINDIR)/peer-setup" ]; then mv -f "$(BINDIR)/peer-setup" "$(BINDIR)/peer-setup.prev"; fi; \
	mv -f "$$peer_staging" "$(BINDIR)/peer"; \
	mv -f "$$setup_staging" "$(BINDIR)/peer-setup"; \
	trap - EXIT; \
	echo "peer install: installed $(BINDIR)/peer and $(BINDIR)/peer-setup ($(TAG), $(COMMIT))"
	@resolved="$$(command -v peer || true)"; \
	if [ "$$resolved" != "$(BINDIR)/peer" ]; then \
	  echo "peer install: INSTALLED BUT NOT RESOLVED: 'command -v peer' returns '$${resolved:-nothing}', expected $(BINDIR)/peer." >&2; \
	  echo "peer install: $(BINDIR) is not on this shell's PATH (or another peer shadows it). Add it in your shell profile (~/.zshrc on macOS; ~/.bashrc or ~/.profile in WSL), open a new shell, and confirm 'command -v peer'." >&2; \
	  exit 1; \
	fi; \
	"$(BINDIR)/peer" version

uninstall-rollback:
	@test -e "$(BINDIR)/peer.prev" -o -e "$(BINDIR)/peer-setup.prev" || { \
	  echo "peer uninstall-rollback: nothing to restore: neither $(BINDIR)/peer.prev nor $(BINDIR)/peer-setup.prev exists." >&2; \
	  exit 1; }
	@if [ -e "$(BINDIR)/peer.prev" ]; then \
	  mv -f "$(BINDIR)/peer.prev" "$(BINDIR)/peer"; \
	  echo "peer uninstall-rollback: restored $(BINDIR)/peer"; \
	else \
	  echo "peer uninstall-rollback: no $(BINDIR)/peer.prev to restore; leaving $(BINDIR)/peer as-is." >&2; \
	fi
	@if [ -e "$(BINDIR)/peer-setup.prev" ]; then \
	  mv -f "$(BINDIR)/peer-setup.prev" "$(BINDIR)/peer-setup"; \
	  echo "peer uninstall-rollback: restored $(BINDIR)/peer-setup"; \
	else \
	  echo "peer uninstall-rollback: no $(BINDIR)/peer-setup.prev to restore; leaving $(BINDIR)/peer-setup as-is." >&2; \
	fi
	@test ! -e "$(BINDIR)/peer" || "$(BINDIR)/peer" version
	@test ! -e "$(BINDIR)/peer-setup" || "$(BINDIR)/peer-setup" version

uninstall:
	@rm -f "$(BINDIR)/peer" "$(BINDIR)/peer.prev" "$(BINDIR)/peer-setup" "$(BINDIR)/peer-setup.prev"
	@echo "peer uninstall: removed $(BINDIR)/peer, $(BINDIR)/peer.prev, $(BINDIR)/peer-setup, and $(BINDIR)/peer-setup.prev."
	@echo "peer uninstall: consumer repositories may still hold CLI-owned state under .peerrobots/ and .agents/events/; remove per-repo if intended."

demos-verify:
	bash demos/verify.sh $(DEMOS_VERIFY_FLAGS)
	$(MAKE) demos-hero-verify

demos-hero-verify:
	bash demos/hero/capture.sh --check

lint-comments:
	go run ./tools/commentlint -check

GUARD_PACKAGES := ./tools/guard ./tools/commentlint ./tools/snapshot ./internal/snapshot
guard:
	@$(MAKE) --no-print-directory -j4 guard-vet-linux guard-vet-darwin guard-vet-windows guard-tests
guard-vet-%:
	GOOS=$* go vet ./...
guard-tests:
	go test -count=1 $(GUARD_PACKAGES)

PRODUCT ?= peer
DISTDIR ?= dist/$(TAG)
.PHONY: release check-release-signing-key release-dry-run
release: check-release-signing-key preflight
	python3 tools/release/package.py --tag "$(TAG)" --product "$(PRODUCT)" --out "$(DISTDIR)" --signing-key "$(SIGNING_KEY)"
	python3 tools/release/attest.py --dist "$(DISTDIR)" --signing-key "$(SIGNING_KEY)"

check-release-signing-key:
	@test -n "$(SIGNING_KEY)" || { \
	  echo "peer release: SIGNING_KEY is required; set SIGNING_KEY to the path of your SSH private key." >&2; \
	  exit 1; }

release-dry-run:
	python3 tools/release/package.py --tag "$(TAG)" --product "$(PRODUCT)" --out "$(DISTDIR)" --dry-run
	python3 tools/release/attest.py --dist "$(DISTDIR)" --dry-run
