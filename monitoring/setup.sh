#!/bin/bash
# Creates the pull key and the Influx settings file. Run it on the home machine.
set -euo pipefail
cd "$(dirname "$0")"
umask 077
[ -f pull_key ] || ssh-keygen -q -t ed25519 -N '' -C clanker-telegraf -f pull_key
read -rp 'Influx organization name: ' org
read -rp 'Influx bucket name [clanker]: ' bucket
read -rsp 'Influx write token (hidden): ' token; echo
printf 'INFLUX_ORG=%s\nINFLUX_BUCKET=%s\nINFLUX_TOKEN=%s\n' "$org" "${bucket:-clanker}" "$token" > influx.env
echo 'Saved. Public key for the server:'
cat pull_key.pub
