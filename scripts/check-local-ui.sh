#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
project="lma-visual-$$"
port="${LMA_VISUAL_PORT:-18080}"
env_file="$(mktemp /tmp/lma-visual-env.XXXXXX)"
output_dir="${LMA_VISUAL_OUTPUT_DIR:-/tmp/lma-visual-$$}"
umask 077

cleanup() {
  docker compose --project-name "$project" --env-file "$env_file" down --volumes --remove-orphans >/dev/null 2>&1 || true
  rm -f "$env_file"
}
trap cleanup EXIT HUP INT TERM

{
  printf 'LMA_DB_ROOT_PASSWORD=%s\n' "$(openssl rand -hex 24)"
  printf 'LMA_DB_PASSWORD=%s\n' "$(openssl rand -hex 24)"
  printf 'LMA_SESSION_SECRET=%s\n' "$(openssl rand -hex 32)"
  printf 'LMA_PEER_SECRET=%s\n' "$(openssl rand -hex 32)"
  printf 'LMA_BOOTSTRAP_ADMIN_PASSWORD=Aa1!%s\n' "$(openssl rand -hex 24)"
  printf 'LMA_BOOTSTRAP_ADMIN_USERNAME=visual_admin\n'
  printf 'LMA_REGISTRATION_MODE=closed\n'
  printf 'LMA_HTTP_PORT=%s\n' "$port"
  printf 'LMA_PUBLIC_URL=http://localhost:%s\n' "$port"
} > "$env_file"

docker compose --project-name "$project" --env-file "$env_file" config --quiet
docker compose --project-name "$project" --env-file "$env_file" up --build --detach

printf 'Waiting for the local stack on port %s...\n' "$port"
ready=0
for attempt in $(seq 1 120); do
  if curl --silent --fail "http://127.0.0.1:$port/readyz" >/dev/null; then
    ready=1
    break
  fi
  sleep 2
done
if [ "$ready" -ne 1 ]; then
  docker compose --project-name "$project" --env-file "$env_file" logs --tail=80
  exit 1
fi

mkdir -p "$output_dir"
LMA_VISUAL_BASE_URL="http://127.0.0.1:$port" \
LMA_VISUAL_ADMIN_PASSWORD="$(sed -n 's/^LMA_BOOTSTRAP_ADMIN_PASSWORD=//p' "$env_file")" \
LMA_VISUAL_OUTPUT_DIR="$output_dir" \
npm --prefix ui run test:visual
printf 'Screenshots saved in %s\n' "$output_dir"
