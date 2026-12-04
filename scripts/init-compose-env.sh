#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
if [ -e .env.compose ]; then
  printf '%s\n' '.env.compose already exists; leaving it unchanged.'
  exit 0
fi

umask 077
{
  printf 'LMA_DB_ROOT_PASSWORD=%s\n' "$(openssl rand -hex 24)"
  printf 'LMA_DB_PASSWORD=%s\n' "$(openssl rand -hex 24)"
  printf 'LMA_SESSION_SECRET=%s\n' "$(openssl rand -hex 32)"
  printf 'LMA_PEER_SECRET=%s\n' "$(openssl rand -hex 32)"
} > .env.compose
printf '%s\n' 'Created private .env.compose for local development.'
