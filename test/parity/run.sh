#!/usr/bin/env bash
# Run from the repository root with the reference binary first.
set -euo pipefail
if [[ $# != 2 || ! -x $1 || ! -x $2 || $1 -ef $2 ]]; then
    echo "Usage: bash test/parity/run.sh UPSTREAM_BINARY PRXY_BINARY" >&2
    exit 2
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go test -mod=readonly -tags=parity -c -o "$tmp/check" ./test/parity
echo '127.0.0.1 localhost api.anthropic.com chatgpt.com api.openai.com' > "$tmp/hosts"
echo 'hosts: files' > "$tmp/nsswitch.conf"
openssl req -new -x509 -nodes -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -days 1 \
    -subj /CN=localhost -addext 'subjectAltName=DNS:api.anthropic.com,DNS:chatgpt.com,DNS:api.openai.com' \
    -keyout "$tmp/receiver.key" -out "$tmp/receiver.crt" 2>/dev/null

# Neither proxy can reach external hosts or read the user's config or accounts.
env -i PATH=/usr/bin:/bin bwrap --unshare-user --unshare-net --unshare-pid --die-with-parent \
    --uid 0 --gid 0 --cap-add CAP_NET_ADMIN --cap-add CAP_NET_BIND_SERVICE \
    --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib /lib64 \
    --proc /proc --dev /dev --tmpfs /tmp --dir /etc --ro-bind "$tmp/hosts" /etc/hosts \
    --ro-bind "$tmp/nsswitch.conf" /etc/nsswitch.conf --ro-bind "$tmp" /fixture \
    --ro-bind "$(realpath "$1")" /upstream --ro-bind "$(realpath "$2")" /prxy \
    --setenv TZ UTC --setenv SSL_CERT_FILE /fixture/receiver.crt --chdir /tmp \
    /bin/sh -ec 'ip link set lo up; exec /fixture/check -test.v -test.timeout=2m'
