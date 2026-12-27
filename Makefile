# Verification gates for this module. `make verify` is the whole gate; the
# parts run on their own too. See docs/verification.md section 8.
#
#   make verify                       static checks, guard and unit tests, e2e
#   make verify TEST_DATABASE_DSN=... the same with the PG side (it must run, not skip)
#   make verify CORES=8               override detected CPU cores (auto, cgroup-aware)
#   make verify P=1                   test packages in parallel (auto from CORES)
#   make verify UNIT_PARALLEL=2       parallel tests inside each unit package (auto from CORES)
#   make verify E2E_PARALLEL=2        parallel tests inside internal/e2e (auto from CORES)
#   make verify MOCHY_REQUIRE_REDIS=1 the Redis hint bus's real-Redis case must run
#   make verify MOCHY_REQUIRE_S3=1    blob/s3's MinIO cases must run
#   make verify MOCHY_REQUIRE_DOCKER=1 the Docker sandbox's real-container cases must run
#
# Four switches turn a skipped external side into a failure, so a run that must
# prove it cannot report the skip as passing (docs/verification.md 2.2, 2.3):
#   MOCHY_REQUIRE_PG=1     a PG test without TEST_DATABASE_DSN fails; set here
#                          whenever the DSN is given
#   MOCHY_REQUIRE_REDIS=1  the real-Redis case fails when docker cannot run a
#                          container; without it that case skips and the bus
#                          still runs on the in-process Redis
#   MOCHY_REQUIRE_S3=1     blob/s3's contract on a MinIO-compatible container and
#                          the server's S3 smoke test fail when docker cannot run
#                          one; without it they skip, and blob/s3's fake-S3 cases
#                          still run
#   MOCHY_REQUIRE_DOCKER=1 environment/sandbox/docker's contract and process cases fail when
#                          no Docker daemon answers; without it they skip, and its
#                          unit cases on a fake client still run

export GOWORK := off

# The desktop's window library (Wails) on its cgo-free backend, for the go
# commands here that compile cmd/desktop: no GUI headers to type-check or
# test it. Builds of the binary (e2e, scripts/desktop/build.sh) name the
# tag themselves.
export GOFLAGS := -tags=purego

# staticcheck 2026.2.2. Releases before it (2025.1.1, 2026.1) cannot read the
# export data of go1.27 and fail on every package.
STATICCHECK_PACKAGE := honnef.co/go/tools/cmd/staticcheck@v0.8.2

# Adaptive concurrency defaults derived from detected logical cores (container
# cgroup-quota aware via scripts/ci/cpu-cores.sh). P * UNIT_PARALLEL stays
# within CORES so 4-core runners run 4 separate package processes (4x1, zero
# intra-package PG template contention) while larger machines (8c/16c+) scale
# both across-package P and intra-package UNIT_PARALLEL. Any variable can still
# be overridden on the command line or via the environment.
ifeq ($(origin CORES), undefined)
CORES := $(shell sh scripts/ci/cpu-cores.sh)
endif
ifeq ($(origin UNIT_PARALLEL), undefined)
UNIT_PARALLEL := $(shell awk -v c="$(CORES)" 'BEGIN { u = int(c / 4); if (u < 1) u = 1; if (u > 4) u = 4; print u }')
endif
ifeq ($(origin P), undefined)
P := $(shell awk -v c="$(CORES)" -v u="$(UNIT_PARALLEL)" 'BEGIN { p = int(c / u); if (p < 1) p = 1; if (p > 8) p = 8; print p }')
endif
ifeq ($(origin E2E_PARALLEL), undefined)
E2E_PARALLEL := $(shell awk -v c="$(CORES)" 'BEGIN { e = int((c + 2) / 2); if (e < 1) e = 1; if (e > 5) e = 5; print e }')
endif

# With a DSN the PG side has to run: a test that skips for a missing DSN fails
# instead. Without one, MOCHY_REQUIRE_PG is left as the caller set it.
ifneq ($(TEST_DATABASE_DSN),)
export TEST_DATABASE_DSN
export MOCHY_REQUIRE_PG := 1
endif

# Keep top-level targets sequential even under `make -j`: TestGuard's deadcode
# pass holds about 2.5 GB and must not overlap with the -race test run, and
# individual recipes manage their own Go test parallelism via P and E2E_PARALLEL.
.NOTPARALLEL:

.PHONY: verify verify-static verify-guard verify-unit verify-test verify-e2e verify-flake verify-fuzz sandbox-helper

sandbox-helper:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/sandbox-helper.amd64 ./cmd/sandbox-helper
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/sandbox-helper.arm64 ./cmd/sandbox-helper

verify: verify-static verify-test verify-e2e

# scripts/guard/singleimpl holds the counters of the single_impl and
# intx_capture ratchets (singleimpl and singleimpl/intx), a nested module so
# this one does not depend on golang.org/x/tools.
SINGLEIMPL := go -C scripts/guard/singleimpl
SKIPCHECKMOD := go -C scripts/guard/skipcheck

# Each OS has production files hidden from the host build.
CHECK_GOOS := linux darwin windows

verify-static:
	@out=$$(gofmt -l .); \
	if [ -n "$$out" ]; then echo "gofmt: unformatted files:"; echo "$$out"; exit 1; fi
	go mod tidy -diff
	$(SINGLEIMPL) mod tidy -diff
	$(SKIPCHECKMOD) mod tidy -diff
	$(SINGLEIMPL) vet ./...
	$(SKIPCHECKMOD) vet ./...
	@tool=$$(mktemp -d); trap 'rm -rf "$$tool"' EXIT; \
	GOBIN=$$tool go install $(STATICCHECK_PACKAGE) || exit $$?; \
	for target in $(CHECK_GOOS); do \
		GOOS=$$target go vet ./... && GOOS=$$target "$$tool/staticcheck" ./... || exit $$?; \
	done; \
	go vet -tags "e2e race" ./internal/e2e/... && \
	"$$tool/staticcheck" -tags "e2e race" ./internal/e2e/...

# The conditions of this run, named in scripts/guard/skips.txt: pg or no-pg by
# whether the PG side runs, no-machine-soak unless the soak runs, and SKIP_ENV,
# a comma list for what this machine lacks (SKIP_ENV=no-docker,no-rg).
SKIP_RUN_ENV := $(if $(TEST_DATABASE_DSN),pg,no-pg)
ifneq ($(SKIP_ENV),)
SKIP_RUN_ENV := $(SKIP_RUN_ENV),$(SKIP_ENV)
endif

SOAK_SKIP_ENV := $(SKIP_RUN_ENV)
ifneq ($(MOCHY_MACHINE_SOAK),1)
SKIP_RUN_ENV := $(SKIP_RUN_ENV),no-machine-soak
endif
ifneq ($(MOCHY_ACTIVITY_SOAK),1)
SKIP_RUN_ENV := $(SKIP_RUN_ENV),no-activity-soak
endif

# scripts/guard/skipcheck runs go test with -json and fails the run on a SKIP
# the ledger does not register for SKIP_RUN_ENV, or on an entry it should
# have seen that did not skip. A nested module, like singleimpl.
SKIPCHECK := $(SKIPCHECKMOD) run . -root ../../.. -env $(SKIP_RUN_ENV)

# verify-test is split into verify-guard and verify-unit so CI can run the
# database-free guard checks alongside the database-backed race suite while
# local `make verify` / `make verify-test` still runs both sequentially.
# Full ./internal/archtest runs in verify-guard (where TestGuard's ~2.5 GB
# deadcode pass runs alone before the race run and static meta-tests like
# TestGuardScripts and TestTypedRules do not drag down verify-unit under -race).
# Plain `go test ./...` still runs all of ./internal/archtest.
# Start the largest integration and stress suites early so other packages can
# run while they finish. go test deduplicates the package list. A hung test
# fails after 15 minutes, inside CI's 30-minute job, and GOTRACEBACK=all prints
# every goroutine's stack, not only the test's.
verify-guard:
	go test -v -count=1 -timeout 15m -run '^TestGuard$$' ./internal/archtest
	$(SKIPCHECKMOD) run . -root ../../.. -env "" go test -race -count=1 -timeout 15m -skip '^TestGuard$$' ./internal/archtest
	$(SINGLEIMPL) test -count=1 ./...
	$(SKIPCHECKMOD) test -count=1 ./...

verify-unit: export GOTRACEBACK := all
verify-unit:
	@pkgs=$$(go list -f '{{if ne .ImportPath "github.com/mochyai/mochy/internal/archtest"}}{{.ImportPath}}{{end}}' ./...) || exit $$?; \
	$(SKIPCHECK) go test -race -count=1 -timeout 15m -p $(P) -parallel $(UNIT_PARALLEL) ./internal/run/app ./internal/host/wire ./internal/work/data $$pkgs

verify-test: verify-guard verify-unit

verify-e2e: export GOTRACEBACK := all
verify-e2e:
	$(SKIPCHECK) go test -race -count=1 -timeout 25m -p $(P) -parallel $(E2E_PARALLEL) -tags e2e ./internal/e2e/...

# Repetition is a check, not a retry: the first failure fails the command.
FLAKE_PKGS := ./internal/tools/app ./internal/execenv/fake ./internal/environment/sandbox/docker \
	./internal/run/app ./internal/run/app/loop ./internal/run/sse ./internal/host/wire \
	./internal/work/app ./internal/machine/app ./internal/machine/execenv \
	./internal/execution/data ./internal/activity/data ./internal/conversation/data \
	./internal/capture/app ./internal/identity/app ./internal/memory/data \
	./internal/model/data/protocol ./internal/egress/egresstest \
	./internal/store/storetest/... ./cmd/server
# Every Fuzz target runs for FUZZ_TIME. The plain test run only replays the
# seeds; this searches past them. go test fuzzes one target of one package per
# run, so the targets are found in the sources. go test prints only the path of
# a failing input, which a CI runner does not keep, so the new input files are
# printed here; saved under testdata/fuzz/<target>/ they replay as a seed.
FUZZ_TIME ?= 20s
verify-fuzz:
	@git grep -l -E '^func Fuzz[A-Za-z0-9_]+\(f \*testing\.F\)' -- '*_test.go' | while read -r file; do \
		pkg=./$$(dirname "$$file"); \
		for target in $$(grep -oE '^func Fuzz[A-Za-z0-9_]+' "$$file" | sed 's/^func //'); do \
			echo "fuzz $$pkg $$target $(FUZZ_TIME)"; \
			go test -run '^$$' -fuzz "^$$target\$$" -fuzztime $(FUZZ_TIME) "$$pkg" && continue; \
			git ls-files --others --exclude-standard -- "$$pkg/testdata/fuzz/$$target" | while read -r input; do \
				echo "failing input $$input:"; cat "$$input"; \
			done; \
			exit 1; \
		done; \
	done

# The flake gate, run by hand from the workflow: the fuzz targets, the history
# packages repeated, the real-binary e2e twice, then every package shuffled
# with the two long measurements switched on. The
# machine soak (MOCHY_MACHINE_SOAK) is skipped everywhere else and registered
# for that in scripts/guard/skips.txt; the idle test (cmd/server) measures a
# short window by default and IDLE_WINDOW here, which has to outlast several
# renewals of the store's liveness row (the TTL is 45s, renewed every 15s).
IDLE_WINDOW ?= 60s
verify-flake: export GOTRACEBACK := all
verify-flake: verify-fuzz
	$(SKIPCHECK) go test -race -count=20 -timeout 60m -p $(P) -parallel $(UNIT_PARALLEL) $(FLAKE_PKGS)
	$(SKIPCHECK) go test -race -count=2 -timeout 25m -p $(P) -parallel $(E2E_PARALLEL) -tags e2e ./internal/e2e/...
	MOCHY_MACHINE_SOAK=1 MOCHY_ACTIVITY_SOAK=1 MOCHY_IDLE_WINDOW=$(IDLE_WINDOW) $(SKIPCHECKMOD) run . -root ../../.. -env $(SOAK_SKIP_ENV) go test -race -count=3 -shuffle=on -timeout 60m -p $(P) -parallel $(UNIT_PARALLEL) -skip '^(TestGuard|TestArchitecture)$$' ./internal/run/app ./internal/host/wire ./internal/work/data ./...
