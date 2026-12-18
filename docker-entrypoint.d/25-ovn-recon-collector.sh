#!/bin/sh
# Point the plugin's /api/v1/ proxy at the collector Service.
#
# The collector locations in /etc/nginx/conf.d/default.conf include the two files written
# here. nginx resolves a host named literally in proxy_pass once, when it starts, and refuses
# to start when the name does not resolve: a plugin deployed without the collector (no
# ovn-recon-collector Service) would never come up. Given the cluster resolver and the pod's
# namespace search domain from /etc/resolv.conf, the files name the collector through a
# variable instead, so nginx looks it up per request (cached for 10 seconds). nginx then starts
# either way, the collector routes answer 502 while there is no collector, and they work as
# soon as its Service exists, without a restart. Where no resolver or cluster search domain
# can be read, the files keep the static form, exactly as before.
#
#   OVN_RECON_NGINX_COLLECTOR_HOST  collector Service name, or a qualified name (default ovn-recon-collector)
#   OVN_RECON_NGINX_COLLECTOR_PORT  collector port (default 8090)
set -eu

host="${OVN_RECON_NGINX_COLLECTOR_HOST:-ovn-recon-collector}"
port="${OVN_RECON_NGINX_COLLECTOR_PORT:-8090}"
dir=/var/cache/nginx/ovn-recon
mkdir -p "$dir"

# As the image's own 15-local-resolvers.envsh reads them: IPv6 servers in brackets.
resolvers=$(awk 'BEGIN{ORS=" "} $1=="nameserver" {if ($2 ~ ":") {print "["$2"]"} else {print $2}}' /etc/resolv.conf 2>/dev/null || true)
resolvers="${resolvers% }"
# The pod's own namespace domain, <namespace>.svc.<cluster domain>: the first search entry with .svc.
domain=$(awk '$1=="search" {for (i = 2; i <= NF; i++) if ($i ~ /\.svc\./) {print $i; exit}}' /etc/resolv.conf 2>/dev/null || true)

case "$host" in
  *.*) fqdn="$host" ;;
  *) fqdn="${domain:+$host.$domain}" ;;
esac

if [ -n "$resolvers" ] && [ -n "$fqdn" ]; then
  lookup="resolver $resolvers valid=10s;
set \$ovn_recon_collector \"$fqdn\";"
  printf '%s\nproxy_pass http://$ovn_recon_collector:%s;\n' "$lookup" "$port" > "$dir/collector.conf"
  # The other locations carry a prefix before /api/v1/; with a variable in proxy_pass the
  # prefix is not replaced, so rewrite the URI to the collector's own path first.
  printf '%s\nrewrite ^.*?/api/v1/(.*)$ /api/v1/$1 break;\nproxy_pass http://$ovn_recon_collector:%s;\n' "$lookup" "$port" > "$dir/collector-api-v1.conf"
  echo "$0: collector at $fqdn:$port, looked up per request"
else
  printf 'proxy_pass http://%s:%s;\n' "$host" "$port" > "$dir/collector.conf"
  printf 'proxy_pass http://%s:%s/api/v1/;\n' "$host" "$port" > "$dir/collector-api-v1.conf"
  echo "$0: no cluster resolver or search domain in /etc/resolv.conf; collector at $host:$port, resolved at start"
fi
