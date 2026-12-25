# External load, soak, and statement-budget harness for the server.
# DIFFTEST_PG_ADMIN_DSN (default the tmpfs test server on 55460) applies.
GO := GOWORK=off go
T := -count=1 -timeout 60m

.PHONY: unit static load load-multi load-mix load-stream budget budget-computer load-admit soak load-many load-fanout

# A new session's POST to RUN_STARTED while 32 conversations keep the server
# and PostgreSQL busy. Every probe must start (the gate); the latency is
# reported to .cache/load/admit-<stamp>.json and never asserted. Outside the
# default job: it is a measurement, not a pass/fail comparison.
load-admit:
	$(GO) test -count=1 -timeout 15m -run '^TestAdmitLatencyUnderPGLoad$$' -v ./load -admit

# Soaks. First the leak soak: one instance, 8 conversations, one background
# command a minute for DIFFTEST_SOAK_MINUTES (default 30, the full form).
# Goroutines, file descriptors, PostgreSQL connections, pending inbox rows
# and spools must come back to baseline (±5%, a floor of one unit), RSS not
# climb. Then the back-to-back soak: one branch, DIFFTEST_SOAK_TURNS turns
# (default 500, the full form) with a tool round each, statements per turn
# read on the wire by pgwire; the soaked branch is then read against a fresh
# one in alternating blocks, and the median paired difference may not exceed
# the recorded replay budget (a turn replays the whole uncompacted history
# and PostgreSQL flushes streams every 50 ms), while no live execution,
# pending inbox item or unretired work row may grow. Both are outside the
# default job and long. The leak soak's first minute warms the paths and its
# connections, so the baseline is steady state; smoke both with
# DIFFTEST_SOAK_MINUTES=2 DIFFTEST_SOAK_TURNS=20.
soak:
	$(GO) test -count=1 -timeout 60m -run '^TestSoak$$' -v ./newsys -soak
	$(GO) test -count=1 -timeout 60m -run '^TestBackToBackTurnsKeepStatementsFlat$$' -v ./newsys -soakflat

# 200 background commands over 20 branches ending out of order; every one
# runs (no capacity rejection) and leaves exactly one task notification,
# which wakes its run once. Outside the default job.
load-many:
	$(GO) test -count=1 -timeout 20m -run '^TestManyBackgroundCommands$$' -v ./newsys -many

# 20 running branches on two single-form instances sharing one PostgreSQL,
# 200 run readers and 50 activity readers. Every reader of a branch must see
# the identical frame sequence, p99 delivery under 2 s on an idle host, no
# backend idle in a transaction while readers wait, and the goroutines back
# to baseline. On a loaded host set DIFFTEST_FANOUT_DELIVERY_BUDGET (e.g. 5s);
# the measured p99 is still logged. Outside the default job.
load-fanout:
	$(GO) test -count=1 -timeout 20m -run '^TestLoadFanout$$' -v ./load -fanout

# gofmt and vet; .cache holds exported trees of other modules, not ours.
static:
	@out=$$(gofmt -l . | grep -v '^.cache/'); \
	if [ -n "$$out" ]; then echo "gofmt: unformatted files:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...

unit:
	$(GO) test $(T) -short ./...

# Load benchmark of the server at HEAD; results in .cache/load/<stamp>.{json,md}.
# Then load-multi. Not in the CI harnesses job: the full run takes minutes.
load:
	$(GO) test -count=1 -timeout 40m -run '^TestLoad$$' -v ./load -load
	$(MAKE) load-multi

# Two server instances on one PostgreSQL, 64 sessions of 10 rounds
# (DIFFTEST_MULTI_SESSIONS and DIFFTEST_MULTI_ROUNDS change it), every turn
# on the other instance than the one before. Fails on a turn in error, unsent
# or never settled on either instance's list, a model call off the plan, a
# charge missing, doubled or another reply's, or a lease generation that went
# back. Latency is reported to .cache/load/multi-<stamp>.json, never asserted.
load-multi:
	$(GO) test -count=1 -timeout 40m -run '^TestLoadMulti$$' -v ./load -multi

# Mixed-action gate as an explicit ratio (5 send, 1 stop, 1 send-now, 1 fork,
# 1 delete, 1 ask) gating each effect: a stop ends its run without a retry, a
# send-now admits its queued message exactly once, a fork opens a second
# branch, a delete removes it, and an answer resumes its question; every turn
# must finish and the error count is zero. Outside the default job, so make
# load keeps the send-only workload and its numbers.
# DIFFTEST_MIX_CONVERSATIONS (default 5) and DIFFTEST_MIX_ACTIONS (default
# 10) shrink a smoke run.
load-mix:
	$(GO) test -count=1 -timeout 20m -run '^TestLoadMix$$' -v ./load -mix

# The server at HEAD and load/budget.json's reference tree side by side under
# its workload, conversations one after another, each database counted on the
# wire: fails on an errored, unsent or unsettled turn, model calls off the
# plan, or statements, transactions or round trips per turn over budget,
# HEAD read as the recorded numbers plus its median difference from the
# reference, so the host's load drops out.
budget:
	$(GO) test -count=1 -timeout 20m -run '^TestBudget$$' -v ./load -budget

# The same comparison under a workload whose tool turns run exec_command on a
# paired computer, each command outliving one 5s pollWait, so the per-turn
# statements include that call-row churn. Outside the default job: it pairs a
# real client and takes minutes. Shrink a smoke run with DIFFTEST_BUDGET_RUNS;
# DIFFTEST_RECORD=1 records the reference's absolute numbers instead of checking.
budget-computer:
	$(GO) test -count=1 -timeout 40m -run '^TestComputerBudget$$' -v ./load -budget-computer

# The same benchmark with answers streamed as real ones are (300 chunks 30ms
# apart), where the stream's own cost shows; the default 4 chunks hide it.
# One level, one run: each turn takes about 9s of model time.
load-stream:
	$(GO) test -count=1 -timeout 40m -run '^TestLoad$$' -v ./load -load -levels 64 -runs 1 -chunks 300 -interval 30ms
