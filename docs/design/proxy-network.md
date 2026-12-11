# Development proxy network

AVM.app uses `proxy.conf` inside the AVM profile unless launch supplies
`--proxy-config`. When the active file is absent, the gateway still
answers DHCP and gateway ARP. DNS and outbound TCP do not open upstream
connections. To activate the first proxy configuration while the guest
is running, use `proxy-switch <profile-path>/proxy.conf <candidate-file>`.
The command probes the candidate before creating the active file.
If the probe fails, AVM reports whether it could not reach the first
proxy, establish the second hop, connect to the DNS destination through
the second proxy, or complete the DNS exchange.
In the app, Network → Load Proxy Configuration uses the same probe and
activates the selected file on success. Network → Restart Proxy replaces
the gateway process on the existing virtual network socket. Both actions
leave the VM running.
Use Network → Check Proxy Connection or `proxy-check <active-file>`
to probe both hops and DNS without replacing the configuration.
In a macOS 15.6.1 guest test, DNS timed out before the first activation.
After activating through the CLI, the guest resolved a test hostname and
fetched HTTP through both loopback hops. Its boot time was unchanged.
The graphical file picker also applied the test chain and displayed the
success alert after the fixture responded to the probe.
The socketpair tests exercise the offline
lease and DNS timeout, and the macOS guest emitted a matching DHCP
request and received a lease ACK on an offline launch.

Start AVM.app with `start --proxy-config <active-file>`. The file's first
line is the numeric IP and port of the first SOCKS5 server; the second
line is the second SOCKS5 server’s hostname or IP address and port. Use
brackets for an IPv6 literal. The first proxy receives the second-hop
address in SOCKS5 format and resolves it if it is a hostname. Optionally add the
second-hop username and password on lines three and four, and the
first-hop username and password on lines five and six. Leave lines three
and four empty if only the first hop requires authentication.

Use the avm-vm binary inside AVM.app to run `proxy-switch <active-file>
<candidate-file>`. Pass the same active file used when starting the VM.
The helper checks DNS over the candidate chain before atomically replacing
the active file. The gateway checks for changes and closes its old TCP session.
Run `proxy-restart` against the running profile to restart the gateway
process even while upstream is unavailable. The active configuration
stays in place. The older `proxy-restart <active-file>` form still probes
and reapplies the same file.
If the proxy helper exits, AVM launches a replacement on the same virtual
network socket. The guest has no alternate network attachment during recovery.
The live CLI restart replaced the gateway PID both with no active config
and with a configured first hop that refused connections. In both cases,
the same VM process stayed running. The offline config's checksum was
unchanged by the restart.

## Evidence

On macOS 15.6.1 (24G90), the guest applied the DHCP lease and chose
10.77.0.1 as its default gateway and DNS server. A normal curl hostname
request resolved through both simulated SOCKS hops and then fetched a
test response on the transparent TCP path. Rejecting either SOCKS
handshake caused curl to fail and DNS to time out. A targeted guest
test against a test IPv4 address returned curl status 56 for each hop
rejection. After reinstating the loopback fixture, guest DNS and HTTP
worked again with the Ethernet link active and guest boot time unchanged.
A live switch cut the
old upstream connection during an HTTP download and a subsequent
request used the new chain; the VM process did not restart. The configuration
test also verified that a successful same-configuration restart replaces the
active file. In a live same-configuration restart, an old HTTP stream was
closed within the polling window, and new guest DNS and HTTP requests
worked without changing the guest boot time. In a separate live check,
terminating the helper produced a
new helper PID while the VM PID and running state remained unchanged.
With the helper suspended in the live guest test, the guest Ethernet link
stayed active and a TCP request and DNS query both timed out. After the helper
was terminated and replaced, `tests/guest-network.py` passed again for
guest system DNS and transparent HTTP through the two loopback test hops.

After starting the Ubuntu egress VM on eu-mini, two temporary SSH-backed
SOCKS5 hops carried HTTPS from the macOS guest to a public IPv4 address.
The observed public source IP matched a request made directly from Ubuntu.
Suspending either SSH hop caused the guest HTTPS request to fail. After
resuming each hop and reloading the profile, HTTPS recovered and the guest
boot time remained unchanged. The proxy probe got a DNS answer through
both hops, but guest queries to the virtual DNS gateway timed out in
this test. A follow-up added and tested the UDP checksum on DNS replies.
The rebuilt gateway returned DNS answers for an injected Ethernet frame
using the same live chain, but macOS guest DNS and hostname-based HTTPS
still timed out. The synthetic frame test isolates the remaining issue
to the live guest path or its workload.
Guest boot tracing then showed the DNS queue filling while each query
waited for a fresh upstream tunnel. The gateway now processes DNS with
a bounded worker pool and reuses resolver connections within the same
configuration. A loopback regression holds one DNS CONNECT open and
checks that a separate DNS query still completes. On the eu-mini chain,
macOS 15.6.1 received two A records for example.net from 10.77.0.1 in
8.367 seconds. Other queries still timed out during bursts. A hostname
HTTPS attempt got past DNS but failed making the TCP connection. Live
guest DNS and HTTPS under normal startup traffic need further work.
The gateway now tracks up to 64 TCP flows by guest and destination
endpoints. Each flow negotiates its own chain while the gateway continues
polling the virtual NIC. A loopback test holds one CONNECT at the first
hop and completes DNS and a second TCP flow to the same destination.
A follow-up regression atomically replaces the configuration with both
flows established and checks that both upstream sockets close. The gateway
drops the old streams when it observes the replacement, before attempting
another transfer of guest bytes buffered by the TCP stack.
On macOS 15.6.1, a live switch to a loopback first proxy and the
SSH-backed Ubuntu exit let the guest fetch example.org and example.net
concurrently. Both returned HTTP 200 and curl reported about 1.19 seconds
for each DNS lookup. The two-remote-SSH lab chain still timed out. Pausing
the loopback proxy blocked guest DNS and HTTPS. The subsequent pause of
the second hop also produced failures, with no healthy baseline immediately
before that pause. The SSH-backed exit then timed out even from a host curl
using the second proxy alone, while curl run directly on Ubuntu returned
HTTP 200. Recovery after the outage was not verified in this run.
In a follow-up, the second SOCKS5 listener reached Ubuntu via an SSH
jump through eu-mini and the Ubuntu guest's private interface. With
the loopback first proxy, pausing the first hop blocked guest DNS and
HTTPS. Resuming it and reloading the profile restored DNS and HTTP 200.
In a separate second-hop test, the guest's public source IP matched the
Ubuntu exit immediately before the pause. DNS and a numeric-address HTTPS
request both failed during the pause. Resuming the SSH process restored
HTTPS with the same exit IP and no change to guest boot time. A later
DNS query and hostname-based HTTPS request timed out again.
The gateway now coalesces a pending DNS datagram and its retransmissions
when the guest source port and DNS payload match. A loopback regression
holds the original lookup open, verifies that a retransmission opens no
additional tunnel, and then completes a different query independently.
The default macOS UNIX datagram socket reported a 4 KiB receive buffer,
and a rapid synthetic Ethernet burst hit ENOBUFS before the gateway saw
all frames. AVM now requests 256 KiB send and receive buffers on both
ends of its VM link. With these buffer sizes, injected Ethernet traffic
through the loopback first proxy and Ubuntu exit returned all 72 DNS
answers across three waves of 24. Each wave finished in 0.60–1.04 seconds,
all 72 retransmissions coalesced, and the gateway reported no full queue
or upstream error. The burst harness used a socketpair, without booting
a macOS guest on the new build.
The new build subsequently cold-booted macOS 15.6.1 and reached the
desktop. The running gateway logged 226 coalesced requests, 55 sent DNS
answers, eight full-queue events and 84 upstream errors at the end of
the first HTTPS attempt. All three concurrent hostname requests timed
out in DNS after 15 seconds. The second SSH-backed SOCKS5 proxy timed
out from the host even after removing the guest's test config. A
separate SSH command running curl on Ubuntu returned HTTP 200. The
cold-boot test did not establish reliable guest connectivity.
An authenticated, temporary SOCKS5 service on Ubuntu's private NIC
removed the previous reverse-forwarding leg. The eu-mini SSH first
hop connected to it directly. After activating this chain, three parallel
hostname HTTPS requests in the running guest returned HTTP 200, with
each system DNS lookup taking about 1.17 seconds. A subsequent baseline
request failed before any fault injection. The gateway probe timed out
establishing hop two through the first proxy, while a TCP connection
from eu-mini directly to the temporary Ubuntu service still succeeded.
This chain also remains unsuitable as a reproducible acceptance fixture.

A later test used two temporary, authenticated SOCKS5 listeners on private
addresses, with eu-mini forwarding directly to the Ubuntu guest. Neither
data hop used SSH dynamic forwarding. The macOS guest passed five consecutive
DNS and hostname HTTPS rounds. Pausing either listener blocked a fresh
gateway DNS query and HTTPS to a literal IPv4 address. Resuming each listener
and restarting the proxy gateway restored DNS and HTTPS. The original VM
process was still running after both restarts, and its start time matched
the guest boot time to within a second. The script's exact boot-time string
comparison did not pass. Both listeners and their private test configuration
were removed. The project owner confirmed that the Ubuntu guest exits
through eu-mini’s Belgian residential connection and that this setup is
accepted for residential-egress testing.

## Remaining limits

- The gateway has a 64-flow TCP limit, including pending proxy handshakes.
  DHCP and gateway DNS continue running while TCP waits for the proxy
  handshake. A socketpair test held a TCP CONNECT open and verified that a
  separate DNS query completed through the chain, then completed the TCP
  handshake and delivered data to the guest. Transparent TCP establishes
  both SOCKS5 hops from the gateway process. On macOS 15.6.1, the updated
  bundle resolved a fresh hostname and fetched HTTP through both test hops
  without starting a local SOCKS relay process. Switching to a different
  local first-hop port closed an active HTTP stream within the polling
  window. The next HTTP request reached the new port, and the guest boot
  time was unchanged.
  Arbitrary UDP and IPv6
  are not forwarded. Socketpair tests send IPv6, UDP to an external DNS
  address, and UDP on port 443 while a proxy is configured. None open
  a proxy connection or receive a gateway response. On a macOS 15.6.1
  guest, a 714-byte TXT response was truncated on UDP. The guest retried
  over TCP and received the full record through the same two test hops.
- Optional authentication on both hops has loopback test coverage.
  Both hops also used authentication in the Belgian residential-egress test.
  A future third-party SOCKS5 provider may have its own compatibility limits.
- The flow-cut check is polled and
  does not imply a zero-length switch window.
- Mock rejections prove the tested requests failed, not the absence of
  all possible leaks under process death, sleep, or host reconfiguration.

Config files must be private regular files owned by the current user
(`chmod 600`); do not put credentials in the repository. SOCKS5
username/password does not by itself encrypt credentials in transit.
