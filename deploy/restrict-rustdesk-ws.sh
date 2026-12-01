#!/bin/sh
# Owns ONLY two explicit INPUT rules per available IP family.
# Never flushes a chain, changes default policies, or modifies other rules.
set -eu

action=${1:-}
case "$action" in
  start|stop) ;;
  *) echo 'Usage: restrict-rustdesk-ws.sh start|stop' >&2; exit 2 ;;
esac

for command in iptables ip6tables; do
  if ! command -v "$command" >/dev/null 2>&1; then
    echo "Missing $command; refusing to leave a potentially exposed IP family" >&2
    exit 1
  fi
  for port in 21118 21119; do
    if [ "$action" = start ]; then
      if ! "$command" -w 5 -C INPUT -p tcp --dport "$port" -m comment --comment nexodesk-block-unused-ws -j DROP 2>/dev/null; then
        "$command" -w 5 -I INPUT 1 -p tcp --dport "$port" -m comment --comment nexodesk-block-unused-ws -j DROP
      fi
    else
      if "$command" -w 5 -C INPUT -p tcp --dport "$port" -m comment --comment nexodesk-block-unused-ws -j DROP 2>/dev/null; then
        "$command" -w 5 -D INPUT -p tcp --dport "$port" -m comment --comment nexodesk-block-unused-ws -j DROP
      fi
    fi
  done
done
