#!/bin/bash
# Phase 0 routing prototype: wan / router / client network namespaces.
# Validates dnsmasq (DHCP+DNS) + nftables NAT + ip_forward combo.
# Must run as root in an environment with netns permission
# (sandbox blocks it; run inside QEMU guest). Touches no real network.
set -u
W=/tmp/moyeos-p0
mkdir -p "$W"
cleanup() {
  for ns in wan router client; do ip netns del $ns 2>/dev/null; done
  pkill -f "dnsmasq.*moyeos-p0" 2>/dev/null
  pkill -f "http.server 18080" 2>/dev/null
}
trap cleanup EXIT
cleanup

for ns in wan router client; do ip netns add $ns || exit 1; done
# wan <-> router, router <-> client
ip link add v-wan type veth peer name v-rwan
ip link add v-lan type veth peer name v-rclient
ip link set v-wan netns wan;    ip link set v-rwan netns router
ip link set v-lan netns router; ip link set v-rclient netns client
ip -n wan addr add 198.51.100.1/24 dev v-wan
ip -n wan link set v-wan up; ip -n wan link set lo up
ip -n router addr add 198.51.100.2/24 dev v-rwan
ip -n router addr add 192.168.50.1/24 dev v-lan
ip -n router link set v-rwan up; ip -n router link set v-lan up
ip -n router link set lo up
ip netns exec router sysctl -qw net.ipv4.ip_forward=1
ip netns exec router ip route add default via 198.51.100.1
ip -n client link set v-rclient up; ip -n client link set lo up

# WAN-side stub services: HTTP server + DNS upstream (dnsmasq stub)
ip netns exec wan python3 -m http.server 18080 --bind 198.51.100.1 \
  --directory "$W" >"$W/http.log" 2>&1 &
echo "moyeos-wan-ok" > "$W/index.html"
ip netns exec wan dnsmasq --no-daemon --port=53 --listen-address=198.51.100.1 \
  --bind-interfaces --no-resolv --no-hosts \
  --address=/example.moyeos/198.51.100.1 >"$W/wan-dns.log" 2>&1 &

# Router: nftables NAT + dnsmasq DHCP/DNS on LAN
ip netns exec router nft -f - <<'NFT'
table ip nat {
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    ip saddr 192.168.50.0/24 oifname "v-rwan" masquerade
  }
}
table inet filter {
  chain forward {
    type filter hook forward priority filter; policy drop;
    iifname "v-lan" oifname "v-rwan" accept
    iifname "v-rwan" oifname "v-lan" ct state established,related accept
  }
}
NFT
echo "NFT_RULES_LOADED"
ip netns exec router dnsmasq --no-daemon --interface=v-lan \
  --bind-interfaces --listen-address=192.168.50.1 \
  --dhcp-range=192.168.50.100,192.168.50.150,12h \
  --dhcp-option=option:router,192.168.50.1 \
  --dhcp-option=option:dns-server,192.168.50.1 \
  --server=198.51.100.1 --no-resolv \
  --dhcp-leasefile="$W/leases" --log-dhcp >"$W/router-dnsmasq.log" 2>&1 &
sleep 1

# Client: DHCP lease via busybox udhcpc or dhclient, whichever exists
cat > "$W/udhcpc.script" <<'EOS'
#!/bin/sh
case "$1" in
  bound|renew)
    ip addr flush dev "$interface"
    ip addr add "$ip/$mask" dev "$interface"
    [ -n "$router" ] && ip route add default via "$router" dev "$interface"
    ;;
esac
EOS
chmod +x "$W/udhcpc.script"
if ip netns exec client busybox udhcpc --help >/dev/null 2>&1; then
  ip netns exec client busybox udhcpc -i v-rclient -n -q -t 5 \
    -s "$W/udhcpc.script" 2>&1 | tail -3
elif ip netns exec client which dhclient >/dev/null 2>&1; then
  ip netns exec client dhclient -v v-rclient 2>&1 | tail -5
else
  echo "NO_DHCP_CLIENT"
fi
echo "-- client addr/route --"
ip -n client addr show v-rclient | grep inet
ip -n client route
echo "-- leases --"; cat "$W/leases" 2>/dev/null
echo "-- DNS via router forwarder --"
ip netns exec client python3 -c "
import socket
q=bytes.fromhex('123401000001000000000000076578616d706c65066d6f79656f730000010001')
s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.settimeout(3)
s.sendto(q,('192.168.50.1',53)); d,_=s.recvfrom(512)
print('DNS_ANSWER_BYTES',len(d), d[-4:].hex())
"
echo "-- HTTP through NAT --"
ip netns exec client python3 -c "
import urllib.request
print(urllib.request.urlopen('http://198.51.100.1:18080/',timeout=5).read().decode().strip())
"
echo "ROUTING_PROTO_DONE"
