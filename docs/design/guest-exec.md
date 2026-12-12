# Guest exec

The agent carries processes and nothing else: one virtio-vsock connection
(port 4050) is one process, as with ssh. Input and output are streamed, the
exit status ends the session, a terminal can be asked for, and closing the
connection ends the process. There is no limit on how many run or on how much
they carry. The frames are described in
`app/Sources/avm-agent/Session.swift`. A guest keeps the agent it was created
with, so what to run is decided on the host: the VM process only joins the
private mode-0600 `exec.sock` to the guest. No SSH or IP route is involved.
During the MVP there is no support for older agents.

The graphical IPSW flow and CLI account-provisioning flow attach the
read-only installer on the first boot. For an existing development guest, restart AVM.app with
`start --guest-bootstrap` to attach the same installer. macOS mounts the
share under `/Volumes/My Shared Files/AVM Guest Agent`. In the guest,
open `Install Guest Agent.command` from that folder in Finder, or run
`bash "/Volumes/My Shared Files/AVM Guest Agent/install-guest-agent.sh"`.
On macOS 15.6.1, double-clicking the Finder entry started the installer
in Terminal and registered the user Agent. The installed binary matched
the bundle's SHA-256, and host exec returned the guest build and propagated
exit status 7.
An explicitly chosen shared folder may be attached at the same time.
On macOS 15.6.1, a guest started with both options read the Agent binary
with the same SHA-256 as the bundle and could not create a file in the
installer share. The separate read/write share passed a host-to-guest
read and a guest-to-host file write in the same boot.
The agent registers as a user LaunchAgent. Subsequent normal boots omit
the installer share. This uses
[Apple's macOS automount tag](https://developer.apple.com/documentation/virtualization/vzvirtiofilesystemdeviceconfiguration/).

On macOS 15.6.1, starting an existing guest with the bootstrap option
created the automounted volume without a guest mount command. The
guest's SHA-256 hashes for both installer files matched the host bundle.
The updated installer was also run inside a separate macOS 15.6.1
development guest. The original exec channel closed as the previous
Agent stopped. The installer exited successfully, the installed binary
matched the supplied hash, and a new host exec returned build 24G90
and propagated a test exit code of 7.

Acceptance: from the host, run `avm exec -- /usr/bin/sw_vers` with no
SSH or uplink; then run `avm exec -- /bin/sh -c 'exit 7'` and check the
host exit code. On the macOS 15.6.1 development guest (24G90), the bootstrap
succeeded after allowing guest Terminal access to the shared volume. After
restarting without the bootstrap share and logging in, the host CLI returned
15.6.1 / 24G90 from sw_vers and propagated exit status 7. Automatic
provisioning from a fresh IPSW remains open.
