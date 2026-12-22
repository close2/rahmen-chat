#!/bin/sh
# Runs the program locally without a login. Arguments are passed on, for
# example: ./dev.sh import-bots seeds/bots.json dev@localhost
set -e
cd "$(dirname "$0")"
[ -f dev.key ] || (umask 077; openssl rand -base64 32 > dev.key)
export DATA_DIR=data MASTER_KEY_FILE=dev.key LISTEN_ADDR="${LISTEN_ADDR:-127.0.0.1:8080}" DEV_TEACHER_EMAIL=dev@localhost
export ALLOWED_LLM_HOSTS="${ALLOWED_LLM_HOSTS:-api.openai.com,api.mistral.ai,http://localhost:11434}"
go build -trimpath .
exec ./rahmen-chat "$@"
