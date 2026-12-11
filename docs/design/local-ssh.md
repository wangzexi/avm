# Local SSH
The development app uses a userspace Ethernet link with no uplink. The
host SSH client connects to 127.0.0.1:2222; the relay initiates TCP to
10.77.0.2:22 on that link. There is no default router or DNS for the guest.
This is independent of Tart and of the future proxy configuration.

The already-running bare CLI has neither a relay nor guest command channel.
Do not mount or modify its live disk. The development app must start after
a clean guest shutdown. Provisioning commands run inside the AVM guest,
never on the host. Guest SSH host keys and the host's client private key
are distinct; only the client public key belongs in the guest.
