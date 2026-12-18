#!/bin/sh
set -eu

# Forward CLI maintenance subcommands directly to yijian-server.
case "${1:-}" in
  example-template|research-retention-preflight|history-backfill|bam-retention|results-parquet|results-import|results-assessment|migrate-legacy-ai)
    exec /app/yijian-server "$@"
    ;;
esac

RUN_MODE="${YIJIAN_RUN_MODE:-all}"
case "$RUN_MODE" in
  all|web|server) ;;
  *)
    echo "YIJIAN_RUN_MODE must be all, web, or server (got: $RUN_MODE)" >&2
    exit 1
    ;;
esac

generate_web_runtime_config() {
  if [ "${NODE_ENV:-}" = "production" ] && [ "${NEXT_PUBLIC_DEV_MOCK_AUTH:-}" = "true" ]; then
    echo "NEXT_PUBLIC_DEV_MOCK_AUTH=true is not allowed in production" >&2
    exit 1
  fi

  API_URL="${YIJIAN_API_URL:-${NEXT_PUBLIC_API_URL:-/api}}"
  BACKEND="${YIJIAN_BACKEND_FLAVOR:-${YIJIAN_BACKEND:-octopus}}"
  SUPPORT_EMAIL="${YIJIAN_SUPPORT_EMAIL:-${NEXT_PUBLIC_SUPPORT_EMAIL:-}}"
  PASSWORD_RESET_ENABLED="${YIJIAN_PASSWORD_RESET_ENABLED:-${NEXT_PUBLIC_PASSWORD_RESET_ENABLED:-false}}"
  DEFAULT_LOCALE="${YIJIAN_DEFAULT_LOCALE-${NEXT_PUBLIC_DEFAULT_LOCALE-zh-CN}}"
  case "$DEFAULT_LOCALE" in
    zh-CN|zh-Hant|en|es-419) ;;
    *)
      echo "YIJIAN_DEFAULT_LOCALE must be zh-CN, zh-Hant, en, or es-419" >&2
      exit 1
      ;;
  esac
  case "$BACKEND" in
    octopus|squid) ;;
    *)
      echo "YIJIAN_BACKEND must be octopus or squid" >&2
      exit 1
      ;;
  esac
  export API_URL BACKEND SUPPORT_EMAIL PASSWORD_RESET_ENABLED DEFAULT_LOCALE

  if [ "$BACKEND" = "squid" ] && [ "${YIJIAN_MANAGED_STORAGE:-}" = "true" ]; then
    YIJIAN_UPLOAD_ORIGINS="$(node <<'NODE'
(async () => {
  const base = process.env.YIJIAN_SERVER_API_URL.replace(/\/$/, '');
  const response = await fetch(base + '/v1/config/upload-origin', { signal: AbortSignal.timeout(5000), redirect: 'error' });
  if (!response.ok) throw new Error();
  const { origin } = await response.json();
  if (origin && !/^https:\/\/[a-z0-9-]+\.cos\.[a-z0-9-]+\.myqcloud\.com$/.test(origin)) throw new Error();
  process.stdout.write(origin || '');
})().catch(() => {
  process.stderr.write('Unable to load the managed upload origin from Squid\n');
  process.exitCode = 1;
});
NODE
)"
    export YIJIAN_UPLOAD_ORIGINS
  fi

  node <<'NODE' > /app/web/public/runtime-config.js
const clean = (value) => String(value || '').replace(/[\r\n]/g, '');
const config = {
  API_URL: clean(process.env.API_URL || '/api'),
  BACKEND: clean(process.env.BACKEND || 'octopus'),
  SUPPORT_EMAIL: clean(process.env.SUPPORT_EMAIL || ''),
  UPLOAD_ORIGINS: clean(process.env.YIJIAN_UPLOAD_ORIGINS || ''),
  PASSWORD_RESET_ENABLED: clean(process.env.PASSWORD_RESET_ENABLED || 'false'),
  RECHARGE_ANALYSIS_MINUTES: {
    singleExome: clean(process.env.YIJIAN_RECHARGE_SINGLE_EXOME_MINUTES),
    familyExome: clean(process.env.YIJIAN_RECHARGE_FAMILY_EXOME_MINUTES),
    baseline: clean(process.env.YIJIAN_RECHARGE_BASELINE_MINUTES),
  },
  DEFAULT_LOCALE: process.env.DEFAULT_LOCALE,
};
process.stdout.write(`window.__YIJIAN_CONFIG__ = ${JSON.stringify(config, null, 2)};\n`);
NODE
}

if [ "$RUN_MODE" = "server" ]; then
  export SERVER_PORT="${SERVER_PORT:-8080}"
  exec /app/yijian-server "$@"
fi

if [ "$RUN_MODE" = "web" ]; then
  generate_web_runtime_config
  cd /app/web
  exec node server.js
fi

# Unified single-port mode:
# - Go yijian-server owns the single exposed container port (PORT, default 3000),
#   serving /api/* and /health directly and reverse-proxying all web traffic to
#   Next.js bound privately on 127.0.0.1:WEB_INTERNAL_PORT.
PUBLIC_PORT="${PORT:-3000}"
if [ -n "${WEB_INTERNAL_PORT:-}" ]; then
  INTERNAL_WEB_PORT="$WEB_INTERNAL_PORT"
elif [ "$PUBLIC_PORT" = "3001" ]; then
  INTERNAL_WEB_PORT="3002"
else
  INTERNAL_WEB_PORT="3001"
fi

if [ "$INTERNAL_WEB_PORT" = "$PUBLIC_PORT" ]; then
  echo "WEB_INTERNAL_PORT ($INTERNAL_WEB_PORT) must differ from PORT ($PUBLIC_PORT)" >&2
  exit 1
fi

export YIJIAN_API_URL="${YIJIAN_API_URL:-/api}"
export YIJIAN_SERVER_API_URL="${YIJIAN_SERVER_API_URL:-http://127.0.0.1:${PUBLIC_PORT}/api}"
generate_web_runtime_config

SERVER_PID=""
WEB_PID=""

shutdown() {
  if [ -n "$SERVER_PID" ]; then
    kill -TERM "$SERVER_PID" 2>/dev/null || true
  fi
  if [ -n "$WEB_PID" ]; then
    kill -TERM "$WEB_PID" 2>/dev/null || true
  fi
}
trap shutdown TERM INT

# Start Next.js first on container loopback only, then expose Go on PUBLIC_PORT.
(
  cd /app/web
  HOSTNAME=127.0.0.1 PORT="$INTERNAL_WEB_PORT" exec node server.js
) &
WEB_PID=$!

SERVER_PORT="$PUBLIC_PORT" \
WEB_UPSTREAM_URL="http://127.0.0.1:${INTERNAL_WEB_PORT}" \
  /app/yijian-server &
SERVER_PID=$!

# Monitor both children: if either exits, terminate the other and propagate exit status.
while true; do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    wait "$SERVER_PID"
    RC=$?
    kill -TERM "$WEB_PID" 2>/dev/null || true
    wait "$WEB_PID" 2>/dev/null || true
    exit "$RC"
  fi
  if ! kill -0 "$WEB_PID" 2>/dev/null; then
    wait "$WEB_PID"
    RC=$?
    kill -TERM "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
    exit "$RC"
  fi
  sleep 1
done
