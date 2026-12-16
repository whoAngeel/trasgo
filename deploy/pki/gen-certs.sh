#!/usr/bin/env bash
# Generate the Trasgo certificates on an offline administration machine.
#
# Usage:
#   deploy/pki/gen-certs.sh OUT_DIR APPS01_DNS [APPS01_IP ...]
#
# Creates two independent CAs (gRPC and NATS) and:
#   grpc/ca.crt, grpc/ca.key                  gRPC CA (ca.key stays offline)
#   grpc/coordinator.crt, .key                server cert, SAN = DNS/IP given
#   grpc/desktop-01.crt, .key                 client cert, URI SAN
#                                             trasgo://worker/desktop-01
#   nats/ca.crt, nats/ca.key                  NATS CA (ca.key stays offline)
#   nats/server.crt, .key                     server cert, SAN = DNS/IP given
#                                             plus nats (compose service name),
#                                             localhost and 127.0.0.1
#
# The script refuses an existing OUT_DIR, so it never overwrites keys. See
# docs/deployment.md for the distribution of each file.
set -euo pipefail

usage() {
	sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
}

[[ $# -ge 2 ]] || usage
out=$1
dns=$2
shift 2
ips=("$@")

WORKER_ID=${TRASGO_WORKER_ID:-desktop-01}
DAYS_CA=${TRASGO_CA_DAYS:-3650}
DAYS_LEAF=${TRASGO_LEAF_DAYS:-825}

[[ ! -e "$out" ]] || {
	echo "gen-certs.sh: $out already exists; refusing to overwrite keys" >&2
	exit 1
}
umask 077
mkdir -p "$out/grpc" "$out/nats"

san_list() {
	local extra=$1 san="DNS:$dns" ip
	for ip in "${ips[@]}"; do
		san+=",IP:$ip"
	done
	[[ -z "$extra" ]] || san+=",$extra"
	printf '%s' "$san"
}

new_ca() {
	local dir=$1 cn=$2
	openssl ecparam -name prime256v1 -genkey -noout -out "$dir/ca.key"
	openssl req -x509 -new -key "$dir/ca.key" -sha256 -days "$DAYS_CA" \
		-subj "/CN=$cn" \
		-addext "basicConstraints=critical,CA:true" \
		-addext "keyUsage=critical,keyCertSign,cRLSign" \
		-out "$dir/ca.crt"
}

# leaf DIR NAME CN EXT_TEXT
leaf() {
	local dir=$1 name=$2 cn=$3 ext=$4
	openssl ecparam -name prime256v1 -genkey -noout -out "$dir/$name.key"
	openssl req -new -key "$dir/$name.key" -subj "/CN=$cn" -out "$dir/$name.csr"
	printf '%s\n' "$ext" >"$dir/$name.ext"
	openssl x509 -req -in "$dir/$name.csr" -sha256 -days "$DAYS_LEAF" \
		-CA "$dir/ca.crt" -CAkey "$dir/ca.key" -CAcreateserial \
		-extfile "$dir/$name.ext" -out "$dir/$name.crt" 2>/dev/null
	rm -f "$dir/$name.csr" "$dir/$name.ext"
}

new_ca "$out/grpc" "trasgo-grpc-ca"
leaf "$out/grpc" coordinator coordinator "basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=$(san_list "")"
leaf "$out/grpc" "$WORKER_ID" ignored "basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
subjectAltName=URI:trasgo://worker/$WORKER_ID"

new_ca "$out/nats" "trasgo-nats-ca"
leaf "$out/nats" server "$dns" "basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=$(san_list "DNS:nats,DNS:localhost,IP:127.0.0.1")"

rm -f "$out"/*/ca.srl
chmod 0644 "$out"/*/*.crt

openssl verify -CAfile "$out/grpc/ca.crt" \
	"$out/grpc/coordinator.crt" "$out/grpc/$WORKER_ID.crt"
openssl verify -CAfile "$out/nats/ca.crt" "$out/nats/server.crt"
echo "certificates written to $out (keep grpc/ca.key and nats/ca.key offline)"
