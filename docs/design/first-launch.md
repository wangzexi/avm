# First launch

On first launch, AVM offers a prepared local template or an Apple IPSW.
Both create a local guest and open its window. The template path skips Setup
Assistant if it was completed in the source guest. The source must be shut down.
Use only templates you trust: they include the disk's users and data.
AVM generates a new machine identifier and Ethernet MAC for each import.

On macOS 15.6.1, a local template booted with a distinct identifier and MAC;
after login, its existing AVM Agent responded to host exec without reinstalling.
The Finder launch path was also exercised in a separate profile: the template
picker created a guest and opened its window, and status returned running.

The IPSW path displays install progress. The Cancel Installation button
uses Apple's installer cancellation API after installation begins. A
cancelled install is never moved into the active guest bundle.
The button follows the installer's cancellability and is disabled
when installation ends. On a test host with 49 GiB free, a CLI attempt
to create a 48 GiB guest failed the storage preflight and left neither
an installed bundle nor an installation staging directory. Cancellation
during a live restore was not exercised in that run.
When both the host and the IPSW
support macOS 27 guest provisioning, the graphical installer offers to
set the guest password before installation. For CLI installs, run
`avm-vm start --provision-account` on the first boot of the fresh guest
and enter the password at the terminal prompt. AVM requests an `admin`
account and automatic login through
[Apple guest provisioning](https://developer.apple.com/documentation/virtualization/vzmacguestprovisioningoptions).
Scripts can instead use `avm-vm start --provision-password-stdin` to
provide one UTF-8 password line via a pipe, without putting a password
in command arguments or configuration files.
Alternatively, `avm-vm create --unattended <local.ipsw> [disk-GiB]`
reads the password from standard input, restores the image, and starts
the guest with account provisioning in one process. The CLI checks the
host before creating profile data and checks the restore version and
password before creating the virtual disk.
The host remains on macOS 26.6, so the provisioning boot itself has yet
to be exercised. Older guests still require Setup Assistant. Guest Agent
installation after IPSW restore remains a separate step. Both the
graphical IPSW flow and CLI account provisioning attach the installer
as a read-only share. Release packaging
contains no Apple guest image.

AVM records the restore's macOS major version and whether the guest was
imported from a template. The CLI rejects provisioning for known older
restores and newly imported templates. Older AVM settings files still load.

## Guest lifecycle

The Virtual Machine menu can request shutdown or offer to move the guest
bundle to Trash after a clean shutdown. AVM keeps the guest lock until it
exits. A shutdown timeout cancels the pending move to Trash.

If the guest cannot shut down cleanly, `avm-vm stop --force` uses Apple's
VM stop API. It can lose unsaved guest data. It waits for the disk lock
to be released and leaves the guest bundle installed. On macOS 15.6.1,
the command stopped a running test guest before its user Agent was
available. CLI status reported installed and stopped, the disk inode
was unchanged, and a second invocation reported that the guest was
already stopped.

On the macOS 15.6.1 development guest, the delete menu displayed its
confirmation dialog, and cancelling returned to the guest window.
After login, Shut Down Guest exited normally. The CLI subsequently
reported the guest as installed and stopped, and the disk still existed.
The confirmed GUI path was exercised on a disposable template clone.
The clone had a new machine identifier and MAC, booted to macOS 15.6.1,
and exited after choosing Shut Down and Move to Trash. The CLI then
reported no installed guest for the test profile. The clone's marker
was present in Trash and the source VM's disk remained at its original path.
The CLI rejected deletion while the development guest was running and
its disk remained present. In a separate disposable profile, deletion
moved a test bundle to macOS Trash. The original bundle path disappeared,
the CLI reported no installed guest, and the test marker in Trash matched.
