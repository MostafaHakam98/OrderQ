#!/bin/sh
# Checks the running bot is a working deploy: the unit tests pass, the
# container runs the deploy image (no testing commands, no /eval), WhatsApp is
# connected, the model and OrderQ answer, and nothing failed since it started.
# Run it from the repo after `docker compose up -d --build`:
#
#	scripts/check-deploy.sh            # everything
#	SKIP_TESTS=1 scripts/check-deploy.sh   # without the Go tests
#
# The model check sends one tiny request; the model server is shared.
set -u
cd "$(dirname "$0")/.." || exit 1

container=order-bot-orderbot-1
volume=order-bot_data
failed=0
pass() { echo "ok    $1"; }
fail() { echo "FAIL  $1"; failed=1; }
check() { # check <description> <command...>
	d=$1
	shift
	if "$@" >/dev/null 2>&1; then pass "$d"; else fail "$d"; fi
}
setting() { sed -n "s/^$1=//p" .env | tail -n 1; }

# The code.
if [ "${SKIP_TESTS:-}" != 1 ]; then
	check "go vet and go test ./..." docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
		sh -c 'go vet ./... && go test ./...'
fi

# The settings.
check ".env has no BUILD_TARGET (deploy image)" sh -c '! grep -q "^BUILD_TARGET=" .env'
check ".env has no DEV_IMPERSONATE" sh -c '! grep -q "^DEV_IMPERSONATE=" .env'
check ".env has no DEFAULT_CUTOFF_MINUTES (30 minutes)" sh -c '! grep -q "^DEFAULT_CUTOFF_MINUTES=" .env'

# The image.
image=$(docker inspect -f '{{.Config.Image}}' "$container" 2>/dev/null)
check "container runs orderbot:deploy (got ${image:-none})" test "$image" = orderbot:deploy
check "no orderbot:test image left" sh -c '[ -z "$(docker images -q orderbot:test)" ]'
tmp=$(docker create orderbot:deploy 2>/dev/null)
if [ -n "$tmp" ]; then
	check "image has /orderbot" docker cp "$tmp:/orderbot" -
	check "image has no /eval" sh -c "! docker cp $tmp:/eval - >/dev/null 2>&1"
	docker rm "$tmp" >/dev/null
else
	fail "image orderbot:deploy exists"
fi

# The container and its data.
check "container is running" sh -c "[ \"\$(docker inspect -f '{{.State.Running}}' $container)\" = true ]"
check "container hasn't restarted" sh -c "[ \"\$(docker inspect -f '{{.RestartCount}}' $container)\" = 0 ]"
files=$(docker run --rm -v "$volume":/data alpine ls /data 2>/dev/null)
check "WhatsApp login kept (whatsapp.db)" sh -c "echo '$files' | grep -qx whatsapp.db"
check "bot database exists (orderbot.db)" sh -c "echo '$files' | grep -qx orderbot.db"

# The logs since it started.
started=$(docker inspect -f '{{.State.StartedAt}}' "$container" 2>/dev/null)
logs=$(docker logs --since "$started" "$container" 2>&1)
has() { echo "$logs" | grep -q "$1"; }
check "logs: whatsapp connected" has 'INFO  whatsapp connected'
check "logs: started with a 30 minute cutoff" has 'INFO  started .*default_cutoff=30m0s'
check "logs: testing commands off" sh -c "! echo \"\$0\" | grep -q DEV_IMPERSONATE" "$logs"
if [ -n "$(setting ORDERQ_URL)" ]; then
	check "logs: mirroring to OrderQ" has 'INFO  mirroring to OrderQ'
fi
errors=$(echo "$logs" | grep -c ' ERROR ')
check "logs: no ERROR since start ($errors)" test "$errors" = 0
warns=$(echo "$logs" | grep ' WARN ')
[ -n "$warns" ] && echo "note  WARN lines since start (see docs/logging.md):" && echo "$warns" | sed 's/^/      /'

# The services it uses.
if [ "$(setting MODEL_PROVIDER)" = openai ]; then
	body=$(printf '{"model":"%s","messages":[{"role":"user","content":"ok"}],"max_tokens":1}' "$(setting OPENAI_MODEL)")
	check "model answers ($(setting OPENAI_MODEL))" curl -sf -m 60 -H 'Content-Type: application/json' \
		-d "$body" "$(setting OPENAI_BASE_URL)/chat/completions"
fi
if [ -n "$(setting ORDERQ_URL)" ]; then
	login=$(printf '{"username":"%s","password":"%s"}' "$(setting ORDERQ_USERNAME)" "$(setting ORDERQ_PASSWORD)")
	check "OrderQ login works ($(setting ORDERQ_URL))" sh -c "curl -sf -m 10 -H 'Content-Type: application/json' \
		-d '$login' '$(setting ORDERQ_URL)/auth/login/' | grep -q access"
fi

echo
if [ "$failed" = 0 ]; then echo "all checks passed"; else echo "some checks failed"; fi
exit "$failed"
